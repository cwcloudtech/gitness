// Package docker is a small client of the Docker Engine API.
package docker

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// M is a JSON object.
type M = map[string]any

// Client calls the daemon.
type Client struct {
	dial func(ctx context.Context) (net.Conn, error)
	http *http.Client
}

// Error is an error told by the daemon.
type Error struct {
	Code    int
	Message string
}

func (e *Error) Error() string { return e.Message }

// NotFound tells if an error is a missing image or container.
func NotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == http.StatusNotFound
}

// New makes a client of unix:///path or tcp://host:port, with the certificates of DOCKER_CERT_PATH if it's set.
func New(host string) (*Client, error) {
	u, err := url.Parse(host)
	if err != nil {
		return nil, err
	}
	d := &net.Dialer{Timeout: 10 * time.Second}
	c := &Client{}
	switch dir := os.Getenv("DOCKER_CERT_PATH"); {
	case u.Scheme == "unix":
		c.dial = func(ctx context.Context) (net.Conn, error) { return d.DialContext(ctx, "unix", u.Path) }
	case u.Scheme == "npipe" && dialPipe != nil:
		c.dial = func(ctx context.Context) (net.Conn, error) {
			return dialPipe(ctx, strings.ReplaceAll(u.Path, "/", `\`))
		}
	case u.Scheme != "tcp":
		return nil, fmt.Errorf("DOCKER_HOST: unix://, tcp:// or npipe:// (Windows) is expected, got %q", host)
	case dir != "":
		cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem"))
		if err != nil {
			return nil, err
		}
		ca, err := os.ReadFile(filepath.Join(dir, "ca.pem"))
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		pool.AppendCertsFromPEM(ca)
		conf := &tls.Config{Certificates: []tls.Certificate{cert}, RootCAs: pool, ServerName: u.Hostname()}
		c.dial = func(ctx context.Context) (net.Conn, error) {
			return (&tls.Dialer{NetDialer: d, Config: conf}).DialContext(ctx, "tcp", u.Host)
		}
	default:
		c.dial = func(ctx context.Context) (net.Conn, error) { return d.DialContext(ctx, "tcp", u.Host) }
	}
	return Over(c.dial), nil
}

// dialPipe opens a named pipe, on Windows.
var dialPipe func(ctx context.Context, path string) (net.Conn, error)

// Over makes a client from what opens a connection to the daemon.
func Over(dial func(ctx context.Context) (net.Conn, error)) *Client {
	return &Client{dial: dial, http: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) },
	}}}
}

// Close closes the connections that wait for another request.
func (c *Client) Close() { c.http.CloseIdleConnections() }

func (c *Client) request(ctx context.Context, method, path string, headers map[string]string, in any) (*http.Response, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 400 {
		defer res.Body.Close()
		return nil, readError(res)
	}
	return res, nil
}

func readError(res *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(res.Body, 8192))
	var e struct{ Message string }
	if json.Unmarshal(b, &e) != nil || e.Message == "" {
		e.Message = fmt.Sprintf("docker answered %d %s", res.StatusCode, bytes.TrimSpace(b))
	}
	return &Error{res.StatusCode, e.Message}
}

// Call sends in and reads the answer in out. Both can be nil.
func (c *Client) Call(ctx context.Context, method, path string, in, out any) error {
	res, err := c.request(ctx, method, path, nil, in)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if out == nil {
		_, err = io.Copy(io.Discard, res.Body)
		return err
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// Image is what's needed of an image.
type Image struct {
	ID          string `json:"Id"`
	RepoDigests []string
	Config      struct {
		ExposedPorts map[string]any
	}
}

// Image reads a local image.
func (c *Client) Image(ctx context.Context, name string) (Image, error) {
	var img Image
	return img, c.Call(ctx, "GET", "/images/"+name+"/json", nil, &img)
}

// Auth is an access to a registry.
type Auth struct {
	Username      string `json:"username"`
	Password      string `json:"password"`
	ServerAddress string `json:"serveraddress"`
}

// Pull downloads an image.
func (c *Client) Pull(ctx context.Context, name, platform string, auth *Auth) error {
	repo, tag := SplitImage(name)
	q := url.Values{"fromImage": {repo}, "tag": {tag}}
	if platform != "" {
		q.Set("platform", platform)
	}
	headers := map[string]string{}
	if auth != nil {
		b, _ := json.Marshal(auth) // #nosec G117 -- the daemon needs it
		headers["X-Registry-Auth"] = base64.URLEncoding.EncodeToString(b)
	}
	res, err := c.request(ctx, "POST", "/images/create?"+q.Encode(), headers, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	for dec := json.NewDecoder(res.Body); ; {
		var line struct{ Error string }
		if err := dec.Decode(&line); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		if line.Error != "" {
			return errors.New(line.Error)
		}
	}
}

// SplitImage cuts an image in its name and its tag (latest without one) or its digest.
func SplitImage(name string) (repo, tag string) {
	if repo, digest, ok := strings.Cut(name, "@"); ok {
		return repo, digest
	}
	if i := strings.LastIndexByte(name, ':'); i > strings.LastIndexByte(name, '/') {
		return name[:i], name[i+1:]
	}
	return name, "latest"
}

// Registry is the host of the registry of an image.
func Registry(name string) string {
	host, _, ok := strings.Cut(name, "/")
	if !ok || !strings.ContainsAny(host, ".:") && host != "localhost" {
		return "docker.io"
	}
	return host
}

// Create makes a container and returns its id.
func (c *Client) Create(ctx context.Context, name, platform string, config M) (string, error) {
	q := url.Values{"name": {name}}
	if platform != "" {
		q.Set("platform", platform)
	}
	var out struct{ ID string }
	err := c.Call(ctx, "POST", "/containers/create?"+q.Encode(), config, &out)
	return out.ID, err
}

// Start starts a container.
func (c *Client) Start(ctx context.Context, id string) error {
	return c.Call(ctx, "POST", "/containers/"+id+"/start", nil, nil)
}

// Remove deletes a container, running or not, with its anonymous volumes.
func (c *Client) Remove(ctx context.Context, id string) error {
	return c.Call(ctx, "DELETE", "/containers/"+id+"?force=1&v=1", nil, nil)
}

// Logs is the last lines written by a container.
func (c *Client) Logs(ctx context.Context, id string, out io.Writer) error {
	res, err := c.request(ctx, "GET", "/containers/"+id+"/logs?stdout=1&stderr=1&tail=50", nil, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return demux(res.Body, out)
}

// Run starts a stopped container, gives it stdin and copies its output until it ends. It returns its exit code.
// When ctx is done, the container is stopped.
func (c *Client) Run(ctx context.Context, id, stdin string, out io.Writer) (int, error) {
	conn, r, err := c.attach(ctx, id)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	stopped := make(chan struct{})
	release := context.AfterFunc(ctx, func() {
		defer close(stopped)
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_ = c.Call(stop, "POST", "/containers/"+id+"/stop?t=2", nil, nil)
		conn.Close()
	})
	defer func() {
		if !release() {
			<-stopped
		}
	}()
	if err := c.Start(ctx, id); err != nil {
		return 0, err
	}
	go func() {
		_, _ = io.WriteString(conn, stdin)
		if w, ok := conn.(interface{ CloseWrite() error }); ok {
			_ = w.CloseWrite()
		}
	}()
	err = demux(r, out)
	if ctx.Err() != nil {
		return 0, context.Cause(ctx)
	}
	if err != nil {
		return 0, err
	}
	var end struct {
		StatusCode int
		Error      *struct{ Message string }
	}
	if err := c.Call(ctx, "POST", "/containers/"+id+"/wait", nil, &end); err != nil {
		if ctx.Err() != nil {
			return 0, context.Cause(ctx)
		}
		return 0, err
	}
	if end.Error != nil && end.Error.Message != "" {
		return 0, errors.New(end.Error.Message)
	}
	return end.StatusCode, nil
}

// attach opens the raw stream of a container.
func (c *Client) attach(ctx context.Context, id string) (net.Conn, io.Reader, error) {
	conn, err := c.dial(ctx)
	if err != nil {
		return nil, nil, err
	}
	req, _ := http.NewRequest("POST", "http://docker/containers/"+id+"/attach?stream=1&stdin=1&stdout=1&stderr=1", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "tcp")
	if err = req.Write(conn); err != nil {
		conn.Close()
		return nil, nil, err
	}
	r := bufio.NewReader(conn)
	res, err := http.ReadResponse(r, req)
	if err == nil && res.StatusCode != http.StatusSwitchingProtocols && res.StatusCode != http.StatusOK {
		err = readError(res)
	}
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	return conn, r, nil
}

// demux reads the stream of a container without a terminal: an 8 byte header (the stream, 3 zeros, the size) then the text.
func demux(r io.Reader, out io.Writer) error {
	var head [8]byte
	for {
		if _, err := io.ReadFull(r, head[:]); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		if _, err := io.CopyN(out, r, int64(binary.BigEndian.Uint32(head[4:]))); err != nil {
			return err
		}
	}
}
