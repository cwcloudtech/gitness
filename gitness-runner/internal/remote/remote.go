// Package remote runs commands on other machines, over SSH.
package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"gitness-runner/internal/config"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// Client is a connection to a machine.
type Client struct {
	ssh  *ssh.Client
	stop chan struct{}
}

// Dial connects to a machine, trying again until the timeout when nothing answers. A machine that was just created may not
// know its users yet: a refusal is then not final.
func Dial(ctx context.Context, conf config.SSH, host, port string, created bool) (*Client, error) {
	if h, p, err := net.SplitHostPort(host); err == nil {
		host, port = h, p
	}
	address := net.JoinHostPort(host, port)
	options, err := clientConfig(conf, address)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, conf.Timeout)
	defer cancel()
	for {
		c, err := dial(ctx, address, options)
		if err == nil {
			return c, nil
		}
		var unknown *knownhosts.KeyError
		var network net.Error
		silent := errors.Is(err, io.EOF) || errors.As(err, &network)
		if errors.As(err, &unknown) || !silent && !created {
			return nil, fmt.Errorf("ssh %s@%s: %w", conf.User, address, err)
		}
		wait := 2 * time.Second
		if !silent {
			wait = 10 * time.Second // sshd locks out those who are refused too often
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("ssh %s@%s: %w", conf.User, address, err)
		case <-time.After(wait):
		}
	}
}

func clientConfig(conf config.SSH, address string) (*ssh.ClientConfig, error) {
	out := &ssh.ClientConfig{User: conf.User, Timeout: 20 * time.Second}
	if conf.IdentityFile != "" {
		b, err := os.ReadFile(conf.IdentityFile)
		if err != nil {
			return nil, err
		}
		key, err := ssh.ParsePrivateKey(b)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", conf.IdentityFile, err)
		}
		out.Auth = append(out.Auth, ssh.PublicKeys(key))
	}
	if conf.Password != "" {
		out.Auth = append(out.Auth, ssh.Password(conf.Password), ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range answers {
				answers[i] = conf.Password
			}
			return answers, nil
		}))
	}
	if conf.Insecure {
		out.HostKeyCallback = ssh.InsecureIgnoreHostKey() // #nosec G106 -- an option, off by default
		return out, nil
	}
	check, err := knownhosts.New(conf.KnownHosts)
	if err != nil {
		return nil, fmt.Errorf("the known hosts (GITNESS_RUNNER_SSH_KNOWN_HOSTS_FILE): %w", err)
	}
	out.HostKeyCallback = check
	// The server has several keys: ask for one of the kinds that are known.
	var known *knownhosts.KeyError
	if errors.As(check(address, &net.TCPAddr{}, noKey{}), &known) {
		for _, k := range known.Want {
			if kind := k.Key.Type(); kind == ssh.KeyAlgoRSA {
				out.HostKeyAlgorithms = append(out.HostKeyAlgorithms, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256)
			} else {
				out.HostKeyAlgorithms = append(out.HostKeyAlgorithms, kind)
			}
		}
	}
	return out, nil
}

// noKey is a key that no host has.
type noKey struct{}

func (noKey) Type() string                        { return "none" }
func (noKey) Marshal() []byte                     { return []byte("none") }
func (noKey) Verify([]byte, *ssh.Signature) error { return errors.New("not a key") }

func dial(ctx context.Context, address string, conf *ssh.ClientConfig) (*Client, error) {
	conn, err := (&net.Dialer{Timeout: conf.Timeout}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(conf.Timeout))
	c, channels, requests, err := ssh.NewClientConn(conn, address, conf)
	if err != nil {
		conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	out := &Client{ssh: ssh.NewClient(c, channels, requests), stop: make(chan struct{})}
	go out.keepAlive()
	return out, nil
}

// keepAlive closes the connection when the machine doesn't answer any more: its commands then fail.
func (c *Client) keepAlive() {
	for {
		select {
		case <-c.stop:
			return
		case <-time.After(30 * time.Second):
		}
		late := time.AfterFunc(time.Minute, func() { c.ssh.Close() })
		_, _, err := c.ssh.SendRequest("keepalive@openssh.com", true, nil)
		late.Stop()
		if err != nil {
			return
		}
	}
}

// Close ends the connection.
func (c *Client) Close() {
	close(c.stop)
	c.ssh.Close()
}

// Dial opens a connection from the machine, to a Unix socket for example.
func (c *Client) Dial(ctx context.Context, network, address string) (net.Conn, error) {
	return c.ssh.DialContext(ctx, network, address)
}

// Run runs a command and gives its exit code. When ctx is done it returns at once, and the command still runs.
func (c *Client) Run(ctx context.Context, command string, stdin io.Reader, out io.Writer) (int, error) {
	s, err := c.ssh.NewSession()
	if err != nil {
		return 0, err
	}
	defer s.Close()
	s.Stdin, s.Stdout, s.Stderr = stdin, out, out
	if err := s.Start(command); err != nil {
		return 0, err
	}
	done := make(chan error, 1)
	go func() { done <- s.Wait() }()
	select {
	case <-ctx.Done():
		return 0, context.Cause(ctx)
	case err = <-done:
	}
	var exit *ssh.ExitError
	if errors.As(err, &exit) {
		return exit.ExitStatus(), nil
	}
	return 0, err
}

// Output is what a command writes. A command that fails is an error.
func (c *Client) Output(ctx context.Context, command string) (string, error) {
	var out strings.Builder
	code, err := c.Run(ctx, command, nil, &out)
	if err == nil && code != 0 {
		err = fmt.Errorf("exit code %d: %s", code, strings.TrimSpace(out.String()))
	}
	return strings.TrimSpace(out.String()), err
}
