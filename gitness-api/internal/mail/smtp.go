package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"time"
)

// How the connection to an SMTP server is protected.
const (
	StartTLS = "starttls"
	TLS      = "tls"
	None     = "none"
)

const smtpTimeout = 30 * time.Second

type smtpServer struct{ Settings }

func newSMTP(s Settings) Adapter {
	if s.Port == 0 {
		s.Port = 587
		if s.Security == TLS {
			s.Port = 465
		}
	}
	return smtpServer{s}
}

func (a smtpServer) Send(ctx context.Context, x Message) error {
	raw, err := compose(x)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, smtpTimeout)
	defer cancel()
	if err := a.deliver(ctx, x.From.Email, x.To, raw); err != nil {
		// 5xx: the server won't change its mind.
		if e := (*textproto.Error)(nil); errors.As(err, &e) && e.Code >= 500 {
			return &Refused{err.Error()}
		}
		return err
	}
	return nil
}

func (a smtpServer) deliver(ctx context.Context, from, to string, raw []byte) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(a.Host, strconv.Itoa(a.Port)))
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if end, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(end)
	}
	settings := &tls.Config{ServerName: a.Host, MinVersion: tls.VersionTLS12, InsecureSkipVerify: a.Insecure} // #nosec G402 -- the administrator chooses it for a relay which signs its own certificate
	if a.Security == TLS {
		conn = tls.Client(conn, settings)
	}
	c, err := smtp.NewClient(conn, a.Host)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	if _, host, ok := strings.Cut(from, "@"); ok {
		if err := c.Hello(host); err != nil {
			return err
		}
	}
	if a.Security == StartTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return &Refused{"the server doesn't offer STARTTLS: choose TLS, or none"}
		}
		if err := c.StartTLS(settings); err != nil {
			return err
		}
	}
	if a.Username != "" {
		if err := a.login(c); err != nil {
			return err
		}
	}
	if err := c.Mail(from); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(raw); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	_ = c.Quit() // accepted: what comes next isn't a failure
	return nil
}

// login uses PLAIN, or LOGIN which is the only one of some servers.
func (a smtpServer) login(c *smtp.Client) error {
	ok, offered := c.Extension("AUTH")
	if !ok {
		return &Refused{"the server doesn't accept an account"}
	}
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	if slices.Contains(strings.Fields(offered), "PLAIN") {
		return command(c, 235, "AUTH PLAIN "+b64("\x00"+a.Username+"\x00"+a.Secret))
	}
	if err := command(c, 334, "AUTH LOGIN"); err != nil {
		return err
	}
	if err := command(c, 334, b64(a.Username)); err != nil {
		return err
	}
	return command(c, 235, b64(a.Secret))
}

func command(c *smtp.Client, want int, text string) error {
	id, err := c.Text.Cmd("%s", text)
	if err != nil {
		return err
	}
	c.Text.StartResponse(id)
	defer c.Text.EndResponse(id)
	_, _, err = c.Text.ReadResponse(want)
	return err
}

// compose writes the message: the text, and the same thing in HTML.
func compose(x Message) ([]byte, error) {
	var b bytes.Buffer
	header := func(name, value string) { fmt.Fprintf(&b, "%s: %s\r\n", name, line(value)) }
	header("From", x.From.String())
	header("To", (Address{Email: x.To}).String())
	if x.ReplyTo != nil {
		header("Reply-To", x.ReplyTo.String())
	}
	header("Subject", mime.QEncoding.Encode("utf-8", line(x.Subject)))
	header("Date", time.Now().Format(time.RFC1123Z))
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	_, host, _ := strings.Cut(x.From.Email, "@")
	header("Message-ID", "<"+hex.EncodeToString(id)+"@"+host+">")
	for _, name := range slices.Sorted(maps.Keys(x.Headers)) {
		header(name, x.Headers[name])
	}
	header("Auto-Submitted", "auto-generated")
	header("MIME-Version", "1.0")
	w := multipart.NewWriter(&b)
	fmt.Fprintf(&b, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", w.Boundary())
	for _, part := range [][2]string{{"text/plain", x.Text}, {"text/html", x.HTML}} {
		p, err := w.CreatePart(textproto.MIMEHeader{"Content-Type": {part[0] + `; charset="utf-8"`}, "Content-Transfer-Encoding": {"quoted-printable"}})
		if err != nil {
			return nil, err
		}
		q := quotedprintable.NewWriter(p)
		if _, err := q.Write([]byte(part[1])); err != nil {
			return nil, err
		}
		if err := q.Close(); err != nil {
			return nil, err
		}
	}
	err := w.Close()
	return b.Bytes(), err
}
