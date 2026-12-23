// Package client speaks the runner protocol of GitLab (/api/v4/runners and /api/v4/jobs).
package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Info tells the server who the runner is.
type Info struct {
	Name         string          `json:"name"`
	Version      string          `json:"version"`
	Revision     string          `json:"revision"`
	Platform     string          `json:"platform"`
	Architecture string          `json:"architecture"`
	Executor     string          `json:"executor"`
	Features     map[string]bool `json:"features"`
}

// Client calls the server.
type Client struct {
	Base     string
	Token    string
	SystemID string
	Info     Info
	http     *http.Client
	last     string // X-GitLab-Last-Update
}

// StatusError is an unexpected answer.
type StatusError struct {
	Code       int
	Message    string
	RetryAfter time.Duration
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("the server answered %d: %s", e.Code, e.Message)
}

// Code is the HTTP status of an error, or 0.
func Code(err error) int {
	var s *StatusError
	if errors.As(err, &s) {
		return s.Code
	}
	return 0
}

// New makes a client. ca is certificates in PEM to trust on top of the system's.
func New(base string, ca []byte) *Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	if len(ca) > 0 {
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		pool.AppendCertsFromPEM(ca)
		t.TLSClientConfig = &tls.Config{RootCAs: pool}
	}
	return &Client{Base: base, http: &http.Client{Transport: t, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return errors.New("too many redirections")
		}
		if r.URL.Host != via[0].URL.Host {
			r.Header.Del("Job-Token") // an object storage doesn't have to know it
		}
		return nil
	}}}
}

func (c *Client) do(ctx context.Context, method, path string, headers map[string]string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.Base+"/api/v4"+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "gitness-runner "+c.Info.Version)
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return c.http.Do(req)
}

// call sends JSON and reads JSON in out (which can be nil). An answer other than wanted is a StatusError.
func (c *Client) call(ctx context.Context, method, path string, in, out any, wanted ...int) (*http.Response, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	res, err := c.do(ctx, method, path, map[string]string{"Content-Type": "application/json"}, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	for _, code := range wanted {
		if res.StatusCode == code {
			if out != nil && code != http.StatusNoContent {
				return res, json.NewDecoder(res.Body).Decode(out)
			}
			_, _ = io.Copy(io.Discard, res.Body)
			return res, nil
		}
	}
	return res, statusError(res)
}

func statusError(res *http.Response) error {
	text, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
	after, _ := strconv.Atoi(res.Header.Get("Retry-After"))
	return &StatusError{Code: res.StatusCode, Message: strings.TrimSpace(string(text)), RetryAfter: time.Duration(after) * time.Second}
}

// Registration is what a registration token asks for.
type Registration struct {
	Token          string   `json:"token"`
	Description    string   `json:"description"`
	TagList        []string `json:"tag_list"`
	RunUntagged    bool     `json:"run_untagged"`
	Locked         bool     `json:"locked"`
	MaximumTimeout int      `json:"maximum_timeout,omitempty"`
	Info           Info     `json:"info"`
}

// Register creates the runner and returns its token.
func (c *Client) Register(ctx context.Context, r Registration) (string, error) {
	r.Info = c.Info
	var out struct {
		Token string `json:"token"`
	}
	_, err := c.call(ctx, "POST", "/runners", r, &out, http.StatusCreated)
	return out.Token, err
}

func (c *Client) identity() map[string]any {
	return map[string]any{"token": c.Token, "system_id": c.SystemID, "info": c.Info}
}

// Verify checks the runner's token.
func (c *Client) Verify(ctx context.Context) error {
	_, err := c.call(ctx, "POST", "/runners/verify", c.identity(), nil, http.StatusOK)
	return err
}

// RequestJob asks for a job. It's nil when there's none.
func (c *Client) RequestJob(ctx context.Context) (*Job, error) {
	in := c.identity()
	if c.last != "" {
		in["last_update"] = c.last
	}
	job := &Job{}
	res, err := c.call(ctx, "POST", "/jobs/request", in, job, http.StatusCreated, http.StatusNoContent)
	if err != nil {
		return nil, err
	}
	if res.StatusCode == http.StatusNoContent {
		c.last = res.Header.Get("X-GitLab-Last-Update")
		return nil, nil
	}
	return job, nil
}

// Update is the state of a job.
type Update struct {
	Token         string  `json:"token"`
	State         string  `json:"state"`
	FailureReason string  `json:"failure_reason,omitempty"`
	ExitCode      *int    `json:"exit_code,omitempty"`
	Checksum      string  `json:"checksum,omitempty"`
	Output        *Output `json:"output,omitempty"`
	Info          Info    `json:"info"`
}

// Output describes the whole trace.
type Output struct {
	Checksum string `json:"checksum"`
	Bytesize int    `json:"bytesize"`
}

// Status is what the server says of a job each time it's updated.
type Status struct {
	Job      string        // Job-Status: running, canceling, canceled...
	Interval time.Duration // until the next update, 0 when it isn't told
	Accepted bool          // the final state is known, to send again until the trace is saved
}

func status(res *http.Response) Status {
	if res == nil {
		return Status{}
	}
	n, _ := strconv.Atoi(res.Header.Get("X-GitLab-Trace-Update-Interval"))
	return Status{Job: res.Header.Get("Job-Status"), Interval: time.Duration(n) * time.Second, Accepted: res.StatusCode == http.StatusAccepted}
}

// UpdateJob sends the state of a job.
func (c *Client) UpdateJob(ctx context.Context, id int64, u Update) (Status, error) {
	u.Info = c.Info
	res, err := c.call(ctx, "PUT", fmt.Sprintf("/jobs/%d", id), u, nil, http.StatusOK, http.StatusAccepted)
	return status(res), err
}

// PatchTrace adds a part of the trace, from offset. It returns the size that the server has:
// the caller goes on from there, which also covers a server that lost or already had a part (416).
func (c *Client) PatchTrace(ctx context.Context, id int64, token string, offset int, part []byte, debug bool) (int, Status, error) {
	path := fmt.Sprintf("/jobs/%d/trace?debug_trace=%t", id, debug)
	res, err := c.do(ctx, "PATCH", path, map[string]string{
		"Content-Type": "text/plain", "Job-Token": token, "Content-Range": ContentRange(offset, len(part)),
	}, bytes.NewReader(part))
	if err != nil {
		return offset, Status{}, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusAccepted, http.StatusRequestedRangeNotSatisfiable:
		size, ok := RangeEnd(res.Header.Get("Range"))
		if !ok {
			size = offset + len(part)
			if res.StatusCode != http.StatusAccepted {
				return offset, status(res), statusError(res)
			}
		}
		return size, status(res), nil
	}
	return offset, status(res), statusError(res)
}

// ContentRange is the range of a part of the trace, its last byte included.
func ContentRange(offset, size int) string { return fmt.Sprintf("%d-%d", offset, offset+size-1) }

// RangeEnd reads the size in the Range header of the server: 0-<size>.
func RangeEnd(header string) (int, bool) {
	_, end, ok := strings.Cut(header, "-")
	n, err := strconv.Atoi(strings.TrimSpace(end))
	return n, ok && err == nil && n >= 0
}

// UploadArtifact sends a file. The name is the one shown by the server.
func (c *Client) UploadArtifact(ctx context.Context, id int64, token string, a Artifact, name, file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	pr, pw := io.Pipe()
	form := multipart.NewWriter(pw)
	go func() {
		w, err := form.CreateFormFile("file", name)
		if err == nil {
			_, err = io.Copy(w, f)
		}
		if err == nil {
			err = form.Close()
		}
		pw.CloseWithError(err)
	}()
	defer pr.Close()
	q := url.Values{"artifact_type": {a.Type}, "artifact_format": {a.Format}}
	if a.ExpireIn != "" {
		q.Set("expire_in", a.ExpireIn)
	}
	res, err := c.do(ctx, "POST", fmt.Sprintf("/jobs/%d/artifacts?%s", id, q.Encode()),
		map[string]string{"Content-Type": form.FormDataContentType(), "Job-Token": token}, pr)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		return statusError(res)
	}
	return nil
}

// DownloadArtifacts writes the archive of a job in out.
func (c *Client) DownloadArtifacts(ctx context.Context, id int64, token string, out io.Writer) error {
	res, err := c.do(ctx, "GET", fmt.Sprintf("/jobs/%d/artifacts?direct_download=true", id),
		map[string]string{"Job-Token": token, "Accept": "*/*"}, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return statusError(res)
	}
	_, err = io.Copy(out, res.Body)
	return err
}
