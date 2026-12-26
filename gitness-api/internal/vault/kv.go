package vault

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Item is a folder or a secret. The path of a folder ends with a slash.
type Item struct {
	Name, Path, Description string
	Folder                  bool
}

// Entry is one value of a secret. JSON tells that the value isn't a text: a number, a list...
type Entry struct {
	Key, Value string
	JSON       bool
}

// Secret is a secret of a KV engine.
type Secret struct {
	Path    string
	Entries []Entry
	// Versioned secrets (KV version 2) have a version. A deleted one still has its older versions.
	Versioned, Deleted bool
	Version            int64
	UpdatedAt          string
	data               map[string]any
}

var (
	// ErrExists and ErrChanged are why a secret isn't written.
	ErrExists  = errors.New("there is already a secret at this path")
	ErrChanged = errors.New("somebody has changed this secret in the meantime: open it again")
	// ErrEmpty is a secret without any entry.
	ErrEmpty = errors.New("a secret needs at least one entry: delete the whole secret instead")
	// ErrWrap is a token which can't be unwrapped.
	ErrWrap = errors.New("this secret has already been read, has expired, or doesn't come from this Vault")
	errKV   = errors.New("there is no KV engine at this path, or the token can't see it")
)

// Place checks the path of a folder or of a secret, without its slashes around.
func Place(s string) (string, error) {
	s = strings.TrimSuffix(strings.TrimPrefix(s, "/"), "/")
	if s == "" {
		return "", nil
	}
	if len(s) > 1000 || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return "", errors.New("the path is invalid")
	}
	for part := range strings.SplitSeq(s, "/") {
		if part == "" || part == "." || part == ".." || part != strings.TrimSpace(part) {
			return "", errors.New("the path is invalid")
		}
	}
	return s, nil
}

// engine is the KV engine of a path. Nothing else of Vault can be reached: neither sys nor the other engines.
type engine struct {
	at, rest  string // "secrets/", "team/shop"
	versioned bool
}

func isKV(mount map[string]any) bool { return mount["type"] == "kv" || mount["type"] == "generic" }

func (c *Client) engine(ctx context.Context, path string) (engine, error) {
	mount, err := c.get(ctx, "sys/internal/ui/mounts/"+path)
	var why *Error
	if errors.As(err, &why) && (why.Status == http.StatusForbidden || why.Status == http.StatusNotFound) {
		if err := c.Check(ctx); err != nil {
			return engine{}, err // the token itself
		}
		return engine{}, errKV
	}
	if err != nil {
		return engine{}, err
	}
	at, _ := mount["path"].(string)
	rest, ok := strings.CutPrefix(path+"/", at)
	if !ok || at == "" || !isKV(mount) {
		return engine{}, errKV
	}
	options, _ := mount["options"].(map[string]any)
	return engine{at, strings.TrimSuffix(rest, "/"), options["version"] == "2"}, nil
}

// api is the path of the secret in the API. what is data or metadata, for a versioned engine.
func (e engine) api(what string) string {
	if e.versioned {
		return e.at + what + "/" + e.rest
	}
	return e.at + e.rest
}

// Browse lists a folder, or the KV engines when the path is empty.
func (c *Client) Browse(ctx context.Context, path string) ([]Item, error) {
	out := []Item{}
	if path == "" {
		data, err := c.get(ctx, "sys/internal/ui/mounts")
		if err != nil {
			return nil, err
		}
		mounts, _ := data["secret"].(map[string]any)
		for _, at := range slices.Sorted(maps.Keys(mounts)) {
			if m, _ := mounts[at].(map[string]any); isKV(m) {
				about, _ := m["description"].(string)
				out = append(out, Item{Name: strings.TrimSuffix(at, "/"), Path: "/" + at, Description: about, Folder: true})
			}
		}
		return out, nil
	}
	e, err := c.engine(ctx, path)
	if err != nil {
		return nil, err
	}
	x, err := c.call(ctx, "LIST", strings.TrimSuffix(e.api("metadata"), "/")+"/", nil, nil)
	var why *Error
	if errors.As(err, &why) && why.Status == http.StatusNotFound {
		return out, nil // a folder only exists while it has a secret
	}
	if err != nil {
		return nil, err
	}
	keys, _ := x.Data["keys"].([]any)
	for _, k := range keys {
		if name, _ := k.(string); name != "" {
			out = append(out, Item{Name: strings.TrimSuffix(name, "/"), Path: "/" + path + "/" + name, Folder: strings.HasSuffix(name, "/")})
		}
	}
	// The folders first.
	slices.SortStableFunc(out, func(a, b Item) int {
		if a.Folder != b.Folder {
			if a.Folder {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return out, nil
}

func entries(data map[string]any) ([]Entry, error) {
	out := []Entry{}
	for _, k := range slices.Sorted(maps.Keys(data)) {
		if v, ok := data[k].(string); ok {
			out = append(out, Entry{Key: k, Value: v})
			continue
		}
		raw, err := json.Marshal(data[k])
		if err != nil {
			return nil, err
		}
		out = append(out, Entry{k, string(raw), true})
	}
	return out, nil
}

func (e Entry) value() (any, error) {
	if !e.JSON {
		return e.Value, nil
	}
	var v any
	d := json.NewDecoder(strings.NewReader(e.Value))
	d.UseNumber()
	if err := d.Decode(&v); err != nil || d.More() {
		return nil, errors.New("the entry " + e.Key + " isn't valid JSON")
	}
	return v, nil
}

// Open reads a secret to show or to change it.
func (c *Client) Open(ctx context.Context, path string) (*Secret, error) {
	e, err := c.engine(ctx, path)
	if err != nil {
		return nil, err
	}
	return c.open(ctx, e, path)
}

func (c *Client) open(ctx context.Context, e engine, path string) (*Secret, error) {
	if e.rest == "" {
		return nil, &Error{Status: http.StatusNotFound}
	}
	x, err := c.call(ctx, http.MethodGet, e.api("data"), nil, nil)
	s := &Secret{Path: "/" + path, Versioned: e.versioned, data: x.Data}
	if e.versioned {
		meta, _ := x.Data["metadata"].(map[string]any)
		s.data, _ = x.Data["data"].(map[string]any)
		if n, ok := meta["version"].(json.Number); ok {
			s.Version, _ = n.Int64()
		}
		s.UpdatedAt, _ = meta["created_time"].(string)
		var why *Error
		if errors.As(err, &why) && why.Status == http.StatusNotFound && s.Version > 0 {
			s.Deleted, err = true, nil
		}
	}
	if err != nil {
		return nil, err
	}
	s.Entries, err = entries(s.data)
	return s, err
}

// Save changes some entries of a secret, and keeps the others as they are. create makes a new secret.
func (c *Client) Save(ctx context.Context, path string, set []Entry, remove []string, create bool) (*Secret, error) {
	e, err := c.engine(ctx, path)
	if err != nil {
		return nil, err
	}
	old, err := c.open(ctx, e, path)
	var why *Error
	switch {
	case create && err == nil && !old.Deleted:
		return nil, ErrExists
	case create && e.rest != "" && errors.As(err, &why) && why.Status == http.StatusNotFound:
		old = &Secret{}
	case err != nil:
		return nil, err
	}
	data := maps.Clone(old.data)
	if data == nil {
		data = map[string]any{}
	}
	for _, k := range remove {
		delete(data, k)
	}
	for _, x := range set {
		if data[x.Key], err = x.value(); err != nil {
			return nil, err
		}
	}
	if len(data) == 0 {
		return nil, ErrEmpty
	}
	body := data
	if e.versioned {
		// Vault refuses it if there's another version since the one read above.
		body = map[string]any{"data": data, "options": map[string]any{"cas": old.Version}}
	}
	if _, err := c.call(ctx, http.MethodPost, e.api("data"), nil, body); err != nil {
		if errors.As(err, &why) && strings.Contains(why.Said, "check-and-set") {
			return nil, ErrChanged
		}
		return nil, err
	}
	return c.open(ctx, e, path)
}

// Remove deletes a secret, with all its versions.
func (c *Client) Remove(ctx context.Context, path string) error {
	e, err := c.engine(ctx, path)
	if err != nil {
		return err
	}
	if _, err := c.open(ctx, e, path); err != nil {
		return err
	}
	_, err = c.call(ctx, http.MethodDelete, e.api("metadata"), nil, nil)
	return err
}

// Wrap keeps a copy of some entries in Vault, and gives the token which reads them once, before ttl.
func (c *Client) Wrap(ctx context.Context, list []Entry, ttl time.Duration) (string, error) {
	data := map[string]any{}
	for _, x := range list {
		v, err := x.value()
		if err != nil {
			return "", err
		}
		data[x.Key] = v
	}
	if len(data) == 0 {
		return "", errors.New("there is nothing to share")
	}
	x, err := c.call(ctx, http.MethodPost, "sys/wrapping/wrap", map[string]string{"X-Vault-Wrap-Ttl": strconv.Itoa(int(ttl.Seconds()))}, data)
	if err == nil && x.WrapInfo.Token == "" {
		err = errors.New("this address doesn't answer as Vault")
	}
	return x.WrapInfo.Token, err
}

var wrapToken = regexp.MustCompile(`^[\w.=+/-]+$`)

// Unwrap reads what a token has kept. It can't be read again.
func (c *Client) Unwrap(ctx context.Context, token string) ([]Entry, error) {
	if len(token) > 4000 || !wrapToken.MatchString(token) {
		return nil, ErrWrap
	}
	own := *c
	own.Token = token // it's enough by itself
	x, err := own.call(ctx, http.MethodPost, "sys/wrapping/unwrap", nil, nil)
	var why *Error
	if errors.As(err, &why) && why.Status < http.StatusInternalServerError {
		return nil, ErrWrap
	}
	if err != nil {
		return nil, fmt.Errorf("the secret can't be read: %w", err)
	}
	if x.Data == nil {
		x.Data = x.Auth // "vault token create -wrap-ttl"
	}
	if inner, ok := x.Data["data"].(map[string]any); ok && x.Data["metadata"] != nil {
		x.Data = inner // "vault kv get -wrap-ttl"
	}
	return entries(x.Data)
}
