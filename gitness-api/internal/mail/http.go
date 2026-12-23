package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The providers with an HTTP API. The payloads are the ones of cwmerch and of CWCloud.

type (
	cwcloud  struct{ Settings }
	brevo    struct{ Settings }
	sendgrid struct{ Settings }
	m        = map[string]any
)

func newCWCloud(s Settings) Adapter  { return cwcloud{s} }
func newBrevo(s Settings) Adapter    { return brevo{s} }
func newSendGrid(s Settings) Adapter { return sendgrid{s} }

// The key must not follow a redirection to another server.
var client = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// post sends a JSON, and explains an answer which isn't a success.
func (s Settings) post(ctx context.Context, path, header, key string, body m) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.URL+path, bytes.NewReader(raw))
	if err != nil {
		return &Refused{"the address of the API is invalid"}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(header, key)
	resp, err := client.Do(req)
	if err != nil {
		if e := (*url.Error)(nil); errors.As(err, &e) {
			err = e.Err
		}
		return fmt.Errorf("the server can't be reached: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 2000))
	var told struct{ Status string }
	_ = json.Unmarshal(answer, &told)
	if resp.StatusCode < 300 && told.Status != "ko" { // CWCloud answers 200 when its own provider fails
		return nil
	}
	reason := strings.TrimSpace(fmt.Sprintf("HTTP %d %s", resp.StatusCode, line(strings.ToValidUTF8(string(answer), ""))))
	if s.Secret != "" {
		reason = strings.ReplaceAll(reason, s.Secret, "***")
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusRequestTimeout {
		return &Refused{reason}
	}
	return errors.New(reason)
}

func (a cwcloud) Send(ctx context.Context, x Message) error {
	body := m{"from": x.From.Email, "to": x.To, "subject": line(x.Subject), "content": x.HTML}
	if x.From.Name != "" {
		body["from_name"] = line(x.From.Name)
	}
	if x.ReplyTo != nil {
		body["replyto"] = x.ReplyTo.Email
	}
	return a.post(ctx, "/v1/email", "X-Auth-Token", a.Secret, body)
}

func (a brevo) Send(ctx context.Context, x Message) error {
	body := m{"sender": x.From, "to": []Address{{Email: x.To}}, "subject": line(x.Subject), "htmlContent": x.HTML}
	if x.Text != "" {
		body["textContent"] = x.Text
	}
	if x.ReplyTo != nil {
		body["replyTo"] = x.ReplyTo
	}
	if len(x.Headers) > 0 {
		body["headers"] = x.Headers
	}
	return a.post(ctx, "/smtp/email", "api-key", a.Secret, body)
}

func (a sendgrid) Send(ctx context.Context, x Message) error {
	content := []m{}
	if x.Text != "" { // first, as SendGrid asks
		content = append(content, m{"type": "text/plain", "value": x.Text})
	}
	body := m{"personalizations": []m{{"to": []Address{{Email: x.To}}}}, "from": x.From, "subject": line(x.Subject), "content": append(content, m{"type": "text/html", "value": x.HTML}),
		// The links of a password or of an address must not go through SendGrid.
		"tracking_settings": m{"click_tracking": m{"enable": false, "enable_text": false}, "open_tracking": m{"enable": false}}}
	if x.ReplyTo != nil {
		body["reply_to"] = x.ReplyTo
	}
	if len(x.Headers) > 0 {
		body["headers"] = x.Headers
	}
	return a.post(ctx, "/mail/send", "Authorization", "Bearer "+a.Secret, body)
}
