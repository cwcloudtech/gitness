// Package client calls the REST API of gitness, which is the one of GitLab (/api/v4).
package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gitness-cli/config"
)

// Object is a JSON object.
type Object = map[string]any

// Version is the one of the CLI, sent as the user agent.
var Version = "dev"

var httpClient = &http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
	if req.URL.Host != via[0].URL.Host { // an object storage, which must not get the token
		req.Header.Del("Private-Token")
	}
	if len(via) >= 10 {
		return errors.New("too many redirections")
	}
	return nil
}}

// Error is an answer that isn't a success.
type Error struct {
	Code    int
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("%d: %s", e.Code, e.Message) }

// Code is the HTTP status of an error, or 0.
func Code(err error) int {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return 0
}

// Do sends a request. path starts after /api/v4, or is a path of the server when it starts with /v1/ or /api/.
// The caller closes the body.
func Do(method, path string, body io.Reader, headers map[string]string) (*http.Response, error) {
	path = "/" + strings.TrimLeft(path, "/")
	if !strings.HasPrefix(path, "/api/") && !strings.HasPrefix(path, "/v1/") {
		path = "/api/v4" + path
	}
	req, err := http.NewRequest(method, config.URL()+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "gitness-cli "+Version)
	if token := config.Get("token", ""); token != "" {
		req.Header.Set("Private-Token", token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		defer res.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		return nil, &Error{res.StatusCode, message(b, res.Status)}
	}
	return res, nil
}

// message reads the reason of an error: {"message": "..."}, {"message": {"name": ["..."]}} or {"error": "..."}.
func message(body []byte, status string) string {
	var e struct {
		Message          any
		Error            any
		ErrorDescription string `json:"error_description"`
	}
	if json.Unmarshal(body, &e) != nil {
		return status
	}
	for _, v := range []any{e.Message, e.ErrorDescription, e.Error} {
		switch m := v.(type) {
		case nil:
		case string:
			if m != "" {
				return m
			}
		case map[string]any:
			var parts []string
			for k, x := range m {
				b, _ := json.Marshal(x)
				parts = append(parts, k+" "+strings.Trim(string(b), `[]"`))
			}
			return strings.Join(parts, ", ")
		default:
			b, _ := json.Marshal(m)
			return string(b)
		}
	}
	return status
}

// Call sends in as JSON (nil: no body) and reads the answer, nil when it's empty.
func Call(method, path string, in any) (any, http.Header, error) {
	if in == nil {
		return send(method, path, nil, "")
	}
	b, err := json.Marshal(in)
	if err != nil {
		return nil, nil, err
	}
	return send(method, path, bytes.NewReader(b), "application/json")
}

// CallWithFile is Call with a form, whose field has the content of a file.
func CallWithFile(method, path string, in Object, field, file string) (any, http.Header, error) {
	content, err := os.ReadFile(file) // #nosec G304 -- the user names it
	if err != nil {
		return nil, nil, err
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for k, v := range in {
		list, many := v.([]string)
		if many {
			k += "[]"
		} else {
			list = []string{fmt.Sprint(v)}
		}
		for _, x := range list {
			if err := form.WriteField(k, x); err != nil {
				return nil, nil, err
			}
		}
	}
	w, err := form.CreateFormFile(field, filepath.Base(file))
	if err != nil {
		return nil, nil, err
	}
	if _, err := w.Write(content); err != nil {
		return nil, nil, err
	}
	if err := form.Close(); err != nil {
		return nil, nil, err
	}
	return send(method, path, &body, form.FormDataContentType())
}

func send(method, path string, body io.Reader, kind string) (any, http.Header, error) {
	headers := map[string]string{"Accept": "application/json"}
	if kind != "" {
		headers["Content-Type"] = kind
	}
	res, err := Do(method, path, body, headers)
	if err != nil {
		return nil, nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil || len(bytes.TrimSpace(b)) == 0 {
		return nil, res.Header, err
	}
	out, err := Decode(b)
	return out, res.Header, err
}

// Decode reads JSON, keeping the big integers as they are.
func Decode(b []byte) (any, error) {
	var out any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("the answer isn't JSON: %w", err)
	}
	return out, nil
}

// Get reads an object.
func Get(path string) (Object, error) {
	out, _, err := Call("GET", path, nil)
	o, _ := out.(Object)
	return o, err
}

// List reads a page of a list, or all of them.
func List(path string, query url.Values, all bool) ([]any, error) {
	if all {
		query.Set("per_page", "100")
		query.Set("page", "1")
	}
	list := []any{}
	for {
		out, header, err := Call("GET", WithQuery(path, query), nil)
		if err != nil {
			return nil, err
		}
		page, _ := out.([]any)
		list = append(list, page...)
		next := header.Get("X-Next-Page")
		if !all || next == "" || len(page) == 0 {
			return list, nil
		}
		query.Set("page", next)
	}
}

// WithQuery adds parameters to a path.
func WithQuery(path string, query url.Values) string {
	if len(query) == 0 {
		return path
	}
	return path + map[bool]string{true: "&", false: "?"}[strings.Contains(path, "?")] + query.Encode()
}
