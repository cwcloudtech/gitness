// Package vault reads secrets in HashiCorp Vault or in OpenBao, which has the same API.
package vault

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

// maxAnswer is far more than a secret: Vault refuses the ones over 1 MiB.
const maxAnswer = 4 << 20

// Client calls a Vault.
type Client struct {
	URL, Token string
	HTTP       *http.Client
}

// New prepares a client. insecure accepts a certificate which can't be checked.
func New(address, token string, insecure bool) *Client {
	// #nosec G402 -- the choice of the administrator.
	return &Client{URL: address, Token: token, HTTP: &http.Client{Timeout: 10 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: insecure}, TLSHandshakeTimeout: 5 * time.Second, DisableKeepAlives: true}, //nolint:gosec // the same
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			// A standby node sends to the active one. The token never leaves TLS.
			if len(via) > 2 || via[0].URL.Scheme == "https" && r.URL.Scheme != "https" {
				return http.ErrUseLastResponse
			}
			return nil
		}}}
}

// Address checks the address of a Vault, and removes what the API adds.
func Address(s string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("must be an address such as https://vault.example.com")
	}
	return strings.TrimSuffix(strings.TrimRight(u.String(), "/"), "/v1"), nil
}

// Path is where a secret is: /secrets/team/shop:access_key is the entry access_key of secrets/team/shop.
type Path struct{ Secret, Entry string }

var errPath = errors.New("must be a path in Vault and its entry, such as /secrets/team/shop:access_key")

// ParsePath reads the path of a secret.
func ParsePath(s string) (Path, error) {
	secret, entry, ok := strings.Cut(s, ":")
	secret, rooted := strings.CutPrefix(secret, "/")
	if !ok || !rooted || strings.TrimSpace(entry) == "" || strings.Contains(entry, ":") || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return Path{}, errPath
	}
	for part := range strings.SplitSeq(secret, "/") {
		if part == "" || part == "." || part == ".." || part != strings.TrimSpace(part) {
			return Path{}, errPath
		}
	}
	return Path{secret, entry}, nil
}

// Error is an answer of Vault which isn't a secret.
type Error struct {
	Status int
	Said   string
}

func (e *Error) Error() string {
	switch {
	case e.Status == http.StatusForbidden:
		return "Vault refuses the token (403)"
	case e.Status == http.StatusNotFound:
		return "Vault has no such secret (404)"
	case e.Status == http.StatusServiceUnavailable:
		return "Vault is sealed or in maintenance (503)"
	case e.Said != "":
		return fmt.Sprintf("Vault answered %d: %s", e.Status, e.Said)
	}
	return fmt.Sprintf("Vault answered %d", e.Status)
}

// answer is what Vault says.
type answer struct {
	Data, Auth map[string]any
	WrapInfo   struct{ Token string } `json:"wrap_info"`
	Errors     []string
}

func (c *Client) get(ctx context.Context, path string) (map[string]any, error) {
	x, err := c.call(ctx, http.MethodGet, path, nil, nil)
	return x.Data, err
}

// call sends a request. The answer is also given with an Error: a deleted version is told by a 404.
func (c *Client) call(ctx context.Context, method, path string, headers map[string]string, body any) (x answer, err error) {
	parts := strings.Split(path, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	var send io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return x, err
		}
		send = bytes.NewReader(raw)
	}
	r, err := http.NewRequestWithContext(ctx, method, c.URL+"/v1/"+strings.Join(parts, "/"), send)
	if err != nil {
		return x, err
	}
	r.Header.Set("X-Vault-Token", c.Token)
	r.Header.Set("X-Vault-Request", "true")
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	res, err := c.HTTP.Do(r)
	if err != nil {
		var why *url.Error
		if errors.As(err, &why) {
			err = why.Err // without the address
		}
		return x, fmt.Errorf("Vault can't be reached: %w", err) //nolint:staticcheck // a name
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return x, fmt.Errorf("Vault can't be read: %w", err) //nolint:staticcheck // a name
	}
	if res.StatusCode == http.StatusNoContent {
		return x, nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber() // 12345678901234567890 stays as it is
	bad := d.Decode(&x)
	if res.StatusCode != http.StatusOK {
		said := []rune(strings.Join(x.Errors, ", "))
		return x, &Error{res.StatusCode, string(said[:min(len(said), 300)])}
	}
	if bad != nil {
		return x, errors.New("this address doesn't answer as Vault")
	}
	return x, nil
}

// Check tells why the token can't be used.
func (c *Client) Check(ctx context.Context) error {
	data, err := c.get(ctx, "auth/token/lookup-self")
	if err == nil && data["policies"] == nil {
		return errors.New("this address doesn't answer as Vault")
	}
	return err
}

// Read gives the entries of a secret. The path of a versioned one (KV version 2) may be written
// with or without the "data" of the API.
func (c *Client) Read(ctx context.Context, path string) (map[string]any, error) {
	data, err := c.get(ctx, path)
	var why *Error
	if errors.As(err, &why) && why.Status == http.StatusNotFound {
		versioned := c.versioned(ctx, path)
		if versioned == "" {
			return nil, err
		}
		data, err = c.get(ctx, versioned)
	}
	if err != nil {
		return nil, err
	}
	if inner, ok := data["data"].(map[string]any); ok {
		if _, ok := data["metadata"].(map[string]any); ok {
			return inner, nil
		}
	}
	return data, nil
}

// versioned is the path in the API of a secret of a KV version 2 engine, "" for the others.
func (c *Client) versioned(ctx context.Context, path string) string {
	mount, err := c.get(ctx, "sys/internal/ui/mounts/"+path)
	if err != nil {
		return ""
	}
	options, _ := mount["options"].(map[string]any)
	at, _ := mount["path"].(string)
	rest, ok := strings.CutPrefix(path, at)
	if options["version"] != "2" || at == "" || !ok || strings.HasPrefix(rest, "data/") {
		return ""
	}
	return at + "data/" + rest
}

// Text is an entry as a variable has it: what isn't a text is written in JSON.
func Text(data map[string]any, entry string) (string, error) {
	switch v := data[entry].(type) {
	case nil:
		return "", errors.New("the secret has no entry " + entry)
	case string:
		return v, nil
	default:
		raw, err := json.Marshal(v)
		return string(raw), err
	}
}
