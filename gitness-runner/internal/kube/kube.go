// Package kube is a small client of the Kubernetes API.
package kube

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"gitness-runner/internal/config"
)

// M is a JSON object.
type M = map[string]any

const account = "/var/run/secrets/kubernetes.io/serviceaccount/"

// Client calls the API in a namespace.
type Client struct {
	Namespace string
	base      *url.URL
	token     func(ctx context.Context) (string, error)
	tls       *tls.Config
	http      *http.Client
}

// Error is an error told by the API.
type Error struct {
	Code    int
	Message string
}

func (e *Error) Error() string { return "kubernetes: " + e.Message }

// find reads the access to the cluster: the address of the configuration, a kubeconfig file, the cluster that the program
// runs in, or the file of kubectl.
func find(conf config.Kube) (*access, error) {
	inside := os.Getenv("KUBERNETES_SERVICE_HOST")
	if conf.URL == "" && (conf.Kubeconfig != "" || inside == "") {
		a, err := readKubeconfig(kubeconfigPath(conf), conf.Context)
		if err != nil {
			return nil, fmt.Errorf("not in a cluster, GITNESS_RUNNER_KUBERNETES_URL or GITNESS_RUNNER_KUBERNETES_KUBECONFIG is needed: %w", err)
		}
		return a, nil
	}
	a := &access{address: conf.URL, token: fixed(conf.Token)}
	if conf.Token == "" {
		a.token = tokenFile(account + "token")
	}
	caFile := conf.CAFile
	if a.address == "" {
		a.address = "https://" + net.JoinHostPort(inside, os.Getenv("KUBERNETES_SERVICE_PORT"))
		if caFile == "" {
			caFile = account + "ca.crt"
		}
	}
	b, _ := os.ReadFile(account + "namespace")
	a.namespace = strings.TrimSpace(string(b))
	var err error
	if caFile != "" {
		a.ca, err = os.ReadFile(caFile)
	}
	return a, err
}

// New makes a client.
func New(conf config.Kube) (*Client, error) {
	a, err := find(conf)
	if err != nil {
		return nil, err
	}
	base, err := url.Parse(a.address)
	if err != nil {
		return nil, err
	}
	c := &Client{Namespace: cmp.Or(conf.Namespace, a.namespace, "default"), base: base, token: a.token,
		tls: &tls.Config{ServerName: cmp.Or(a.serverName, base.Hostname()), InsecureSkipVerify: a.insecure}} // #nosec G402 -- an option of the kubeconfig file
	if c.tls.Certificates, err = a.certificates(); err != nil {
		return nil, err
	}
	if len(a.ca) > 0 {
		c.tls.RootCAs = x509.NewCertPool()
		c.tls.RootCAs.AppendCertsFromPEM(a.ca)
	}
	c.http = &http.Client{Transport: &http.Transport{TLSClientConfig: c.tls}}
	return c, nil
}

func (c *Client) request(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.base.String(), "/")+"/api/v1/namespaces/"+c.Namespace+path, body)
	if err != nil {
		return nil, err
	}
	token, err := c.token(ctx)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

// Call sends in and reads the answer in out. Both can be nil. The path starts after the namespace.
func (c *Client) Call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := c.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return readError(res)
	}
	switch w := out.(type) {
	case nil:
		_, err = io.Copy(io.Discard, res.Body)
	case io.Writer:
		_, err = io.Copy(w, res.Body)
	default:
		err = json.NewDecoder(res.Body).Decode(out)
	}
	return err
}

func readError(res *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(res.Body, 8192))
	var e struct{ Message string }
	if json.Unmarshal(b, &e) != nil || e.Message == "" {
		e.Message = fmt.Sprintf("the API answered %d %s", res.StatusCode, bytes.TrimSpace(b))
	}
	return &Error{res.StatusCode, e.Message}
}

// Exec runs a command in a container, gives it stdin and copies its output. It returns its exit code.
// The protocol can't tell the end of stdin: the command has to stop by itself.
func (c *Client) Exec(ctx context.Context, pod, container string, command []string, stdin string, out io.Writer) (int, error) {
	q := url.Values{"container": {container}, "command": command, "stdin": {"1"}, "stdout": {"1"}, "stderr": {"1"}}
	req, err := c.request(ctx, "GET", "/pods/"+pod+"/exec?"+q.Encode(), nil)
	if err != nil {
		return 0, err
	}
	conn, err := c.dial(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	s, err := upgrade(conn, req, "v4.channel.k8s.io")
	if err != nil {
		return 0, err
	}
	done := make(chan struct{})
	defer close(done)
	go s.keepAlive(done)
	go func() {
		for text := stdin; len(text) > 0; {
			n := min(len(text), 32<<10)
			if s.write(opBinary, append([]byte{0}, text[:n]...)) != nil {
				return
			}
			text = text[n:]
		}
	}()
	for {
		message, err := s.read()
		if ctx.Err() != nil {
			return 0, context.Cause(ctx)
		}
		if err != nil {
			return 0, fmt.Errorf("the connection to the container was cut: %w", err)
		}
		if len(message) == 0 {
			continue
		}
		switch message[0] { // the channel
		case 1, 2:
			if _, err := out.Write(message[1:]); err != nil {
				return 0, err
			}
		case 3:
			return exitCode(message[1:])
		}
	}
}

func (c *Client) dial(ctx context.Context) (net.Conn, error) {
	d := &net.Dialer{Timeout: 10 * time.Second}
	host := c.base.Host
	if c.base.Scheme == "https" {
		if c.base.Port() == "" {
			host += ":443"
		}
		return (&tls.Dialer{NetDialer: d, Config: c.tls}).DialContext(ctx, "tcp", host)
	}
	if c.base.Port() == "" {
		host += ":80"
	}
	return d.DialContext(ctx, "tcp", host)
}

// exitCode reads the status sent at the end of a command.
func exitCode(status []byte) (int, error) {
	var st struct {
		Status, Reason, Message string
		Details                 struct {
			Causes []struct{ Reason, Message string }
		}
	}
	if err := json.Unmarshal(status, &st); err != nil {
		return 0, err
	}
	if st.Status == "Success" {
		return 0, nil
	}
	for _, cause := range st.Details.Causes {
		if n, err := strconv.Atoi(cause.Message); cause.Reason == "ExitCode" && err == nil {
			return n, nil
		}
	}
	return 0, &Error{0, st.Message}
}
