// Package notify writes on Discord, in the Slack format of its webhooks: the notices of the
// instance, and the activity of the projects which have their own webhook.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	maxText = 2000 // Discord's limit
	blue    = "#95C8F3"
)

// Message is a notice of the instance, or of a project which has its own webhook. It never
// holds the address of the webhook, a secret read when the message is sent.
type Message struct {
	ProjectID int64  `json:"project_id,omitempty"`
	Title     string `json:"title"`
	Text      string `json:"text"`
}

// Discord sends the messages without slowing the requests down.
type Discord struct {
	token string
	base  string
	queue chan Message
	http  *http.Client

	// Address finds the webhook of a project, "" without any.
	Address func(ctx context.Context, projectID int64) (string, error)
	// Enqueue keeps a message in the database, for Deliver on any instance. Without it, or when
	// it fails (the alert may be about the database), this process sends the message.
	Enqueue func(Message) error
}

// New prepares the notifier. Without a token (or with "changeit") the notices of the
// instance are dropped, the projects' webhooks still work.
func New(token string) *Discord {
	if strings.Contains(token, "changeit") {
		token = ""
	}
	return &Discord{token: token, base: "https://discord.com/api/webhooks/", queue: make(chan Message, 200), http: &http.Client{Timeout: 15 * time.Second}}
}

// Run sends the messages kept in this process until the context ends, then the ones left.
func (d *Discord) Run(ctx context.Context) {
	for {
		select {
		case m := <-d.queue:
			d.sendNow(m)
		case <-ctx.Done():
			for {
				select {
				case m := <-d.queue:
					d.sendNow(m)
				default:
					return
				}
			}
		}
	}
}

// Notify sends a notice of the instance: "[TAG] :emoji: text".
func (d *Discord) Notify(text string) {
	if d.token == "" {
		return
	}
	if !strings.HasPrefix(text, "[") {
		text = "[INFO] " + text
	}
	title, body := split(text)
	d.Send(Message{Title: title, Text: body})
}

// Send gives a message to the queue.
func (d *Discord) Send(m Message) {
	if d.Enqueue != nil {
		err := d.Enqueue(m)
		if err == nil {
			return
		}
		slog.Warn("a Discord message isn't stored, this process sends it", "error", err)
	}
	select {
	case d.queue <- m:
	default:
		slog.Warn("too many Discord messages, this one is dropped", "title", m.Title)
	}
}

// Deliver sends a stored message. An error is worth another try.
func (d *Discord) Deliver(ctx context.Context, payload json.RawMessage) error {
	var m Message
	if err := json.Unmarshal(payload, &m); err != nil {
		return err
	}
	return d.send(ctx, m)
}

func (d *Discord) sendNow(m Message) {
	if err := d.send(context.Background(), m); err != nil {
		slog.Error("a Discord message is lost", "error", err)
	}
}

func (d *Discord) address(ctx context.Context, projectID int64) (string, error) {
	switch {
	case projectID != 0 && d.Address != nil:
		webhook, err := d.Address(ctx, projectID)
		if err != nil || !Webhook(webhook) {
			return "", err
		}
		return strings.TrimSuffix(strings.TrimRight(webhook, "/"), "/slack") + "/slack", nil
	case projectID == 0 && d.token != "":
		return d.base + d.token + "/slack", nil
	}
	return "", nil
}

// split makes the title of a notice from its tag and its emoji.
func split(text string) (title, body string) {
	tag, rest, ok := strings.Cut(strings.TrimPrefix(text, "["), "]")
	if !ok {
		return "", text
	}
	rest = strings.TrimSpace(rest)
	if strings.HasPrefix(rest, ":") {
		if emoji, after, ok := strings.Cut(rest[1:], ":"); ok && !strings.Contains(emoji, " ") {
			return tag + " :" + emoji + ":", strings.TrimSpace(after)
		}
	}
	return tag, rest
}

func (d *Discord) send(ctx context.Context, m Message) error {
	address, err := d.address(ctx, m.ProjectID)
	if err != nil || address == "" { // turned off since
		return err
	}
	if r := []rune(m.Text); len(r) > maxText {
		m.Text = string(r[:maxText-1]) + "…"
	}
	raw, _ := json.Marshal(map[string]any{"attachments": []any{map[string]string{"color": blue, "title": m.Title, "text": m.Text}}})
	status := 0
	for range 2 {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(raw))
		if err != nil {
			return errors.New("the address of the Discord webhook is invalid")
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := d.http.Do(req)
		if err != nil {
			// The address holds the secret: only the cause is given.
			if e, ok := err.(*url.Error); ok {
				err = e.Err
			}
			return fmt.Errorf("Discord can't be reached: %w", err)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		_ = resp.Body.Close()
		if status = resp.StatusCode; status < 300 {
			return nil
		}
		wait, _ := strconv.ParseFloat(resp.Header.Get("Retry-After"), 64)
		if status != http.StatusTooManyRequests || wait > 10 {
			break
		}
		time.Sleep(time.Duration(max(wait, 1) * float64(time.Second)))
	}
	if status != http.StatusTooManyRequests && status < 500 {
		slog.Error("Discord refused a message", "status", status, "project", m.ProjectID)
		return nil // it would again
	}
	return fmt.Errorf("Discord answered %d", status)
}

// Webhook reports the address of a Discord webhook.
func Webhook(address string) bool {
	u, err := url.Parse(address)
	return err == nil && u.Scheme == "https" && u.User == nil && (u.Host == "discord.com" || u.Host == "discordapp.com") &&
		strings.HasPrefix(u.Path, "/api/webhooks/") && !strings.Contains(u.Path, "..") && u.RawQuery == "" && u.Fragment == ""
}
