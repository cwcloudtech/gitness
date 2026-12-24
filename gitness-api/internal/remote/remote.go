// Package remote reads another instance, GitLab or gitness, through the API they share.
package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	perPage  = 100
	maxBody  = 64 << 20
	attempts = 5
	maxWait  = time.Minute
)

// StatusError is an answer which isn't the one expected.
type StatusError struct {
	Code int
	Path string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s: %d %s", e.Path, e.Code, http.StatusText(e.Code))
}

// Code is the HTTP status behind an error, 0 when there's none.
func Code(err error) int {
	var e *StatusError
	if errors.As(err, &e) {
		return e.Code
	}
	return 0
}

// UnreachableError is an instance which doesn't answer, after several attempts.
type UnreachableError struct{ Err error }

func (e *UnreachableError) Error() string { return "the instance doesn't answer: " + e.Err.Error() }
func (e *UnreachableError) Unwrap() error { return e.Err }

// Unreachable reports the errors which another request wouldn't change.
func Unreachable(err error) bool {
	var e *UnreachableError
	return errors.As(err, &e) || Code(err) == http.StatusUnauthorized
}

// Client calls an instance with a personal access token. Its HTTP client must not follow the
// redirections: they would get the token too.
type Client struct {
	URL, Token string
	HTTP       *http.Client
	// Pause is the first wait before another attempt, doubled each time: a second by default.
	Pause time.Duration
}

// CleanURL is the address of an instance, without what people paste with it.
func CleanURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw != "" && !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Hostname() == "" || u.User != nil {
		return "", errors.New("url must be the http or https address of a GitLab or a gitness")
	}
	path := strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/api/v4")
	return u.Scheme + "://" + strings.ToLower(u.Host) + strings.TrimRight(path, "/"), nil
}

func (c *Client) do(ctx context.Context, path string, query url.Values) (*http.Response, error) {
	address := c.URL + path
	if len(query) > 0 {
		address += "?" + query.Encode()
	}
	pause := c.Pause
	if pause == 0 {
		pause = time.Second
	}
	for n := 1; ; n++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("PRIVATE-TOKEN", c.Token)
		req.Header.Set("User-Agent", "gitness")
		res, err := c.HTTP.Do(req)
		wait := pause << (n - 1)
		switch {
		case ctx.Err() != nil:
			if err == nil {
				res.Body.Close()
			}
			return nil, ctx.Err()
		case err != nil:
			if n >= attempts {
				return nil, &UnreachableError{err}
			}
		case res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 502 && res.StatusCode <= 504:
			res.Body.Close()
			if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s > 0 {
				wait = time.Duration(s) * time.Second
			}
			if n >= attempts {
				return nil, &UnreachableError{&StatusError{res.StatusCode, path}}
			}
		case res.StatusCode != http.StatusOK:
			res.Body.Close()
			return nil, &StatusError{res.StatusCode, path}
		default:
			return res, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(min(wait, maxWait)):
		}
	}
}

// Get reads a JSON answer.
func (c *Client) Get(ctx context.Context, path string, query url.Values, out any) (http.Header, error) {
	res, err := c.do(ctx, "/api/v4"+path, query)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if err := json.NewDecoder(io.LimitReader(res.Body, maxBody)).Decode(out); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%s: the answer isn't the one of a GitLab or a gitness", path)
	}
	return res.Header, nil
}

// Open downloads a file. The caller closes it.
func (c *Client) Open(ctx context.Context, path string) (io.ReadCloser, error) {
	res, err := c.do(ctx, path, nil)
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}

// Each reads a list page after page. total is what the instance announces, 0 when it doesn't.
func Each[T any](ctx context.Context, c *Client, path string, query url.Values, f func(list []T, total int) error) error {
	q := url.Values{}
	for k, v := range query {
		q[k] = v
	}
	q.Set("per_page", strconv.Itoa(perPage))
	for page := "1"; page != ""; {
		q.Set("page", page)
		var list []T
		head, err := c.Get(ctx, path, q, &list)
		if err != nil {
			return err
		}
		total, _ := strconv.Atoi(head.Get("X-Total"))
		if err := f(list, total); err != nil {
			return err
		}
		next := head.Get("X-Next-Page")
		if _, told := head[http.CanonicalHeaderKey("X-Next-Page")]; !told && len(list) == perPage { // a proxy may drop it
			n, _ := strconv.Atoi(page)
			next = strconv.Itoa(n + 1)
		}
		if next == page || len(list) == 0 {
			next = ""
		}
		page = next
	}
	return nil
}

// All reads a whole list.
func All[T any](ctx context.Context, c *Client, path string, query url.Values) ([]T, error) {
	all := []T{}
	err := Each(ctx, c, path, query, func(list []T, _ int) error {
		all = append(all, list...)
		return nil
	})
	return all, err
}
