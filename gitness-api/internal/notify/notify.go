// Package notify writes in the chats (Discord, Slack...): the notices of the instance, and the
// activity of the projects.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxText = 2000 // Discord's limit
	blue    = "#95C8F3"
)

// Message is a notice of the instance, or of a project. It never holds the address of the
// webhook, a secret read when the message is sent.
type Message struct {
	Chat      string `json:"chat,omitempty"` // discord when it's empty
	ProjectID int64  `json:"project_id,omitempty"`
	Title     string `json:"title"`
	Text      string `json:"text"`
}

// Notifier sends the messages without slowing the requests down.
type Notifier struct {
	queue chan Message
	http  *http.Client

	mu   sync.Mutex
	last map[string]string // the webhooks of the instance, for when the database is down
	kept []string          // the notices which wait for these webhooks

	// Addresses are the webhooks of a project, or of the instance for 0, by chat.
	Addresses func(ctx context.Context, projectID int64) (map[string]string, error)
	// Client makes the requests to the addresses which can be anywhere.
	Client func(ctx context.Context) *http.Client
	// Enqueue keeps a message in the database, for Deliver on any instance. Without it, or when
	// it fails (the alert may be about the database), this process sends the message.
	Enqueue func(Message) error
}

// New prepares the notifier.
func New() *Notifier {
	return &Notifier{queue: make(chan Message, 200), http: &http.Client{Timeout: 15 * time.Second}}
}

// Run sends the messages kept in this process until the context ends, then the ones left.
func (d *Notifier) Run(ctx context.Context) {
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

// Notify sends a notice of the instance to its chats: "[TAG] :emoji: text".
func (d *Notifier) Notify(text string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	addresses, err := d.addresses(ctx, 0)
	if len(addresses) == 0 {
		if err != nil {
			slog.Warn("the chats of the instance can't be read yet, the notice waits", "error", err)
			d.keep(text)
		}
		return
	}
	if !strings.HasPrefix(text, "[") {
		text = "[INFO] " + text
	}
	title, body := split(text)
	for _, chat := range slices.Sorted(maps.Keys(addresses)) {
		m := Message{Chat: chat, Title: title, Text: body}
		if err != nil { // without the database
			d.push(m)
			continue
		}
		d.Send(m)
	}
}

// keep holds a notice until the chats of the instance can be read: the database may not be ready
// for that yet at the start, when no address is known.
func (d *Notifier) keep(text string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.kept) == cap(d.queue) {
		slog.Warn("too many notices wait for the database, this one is dropped")
		return
	}
	if d.kept = append(d.kept, text); len(d.kept) == 1 {
		go d.release()
	}
}

func (d *Notifier) release() {
	for wait := time.Second; ; wait = min(2*wait, time.Minute) {
		time.Sleep(wait)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, err := d.addresses(ctx, 0)
		cancel()
		if err == nil {
			break
		}
	}
	d.mu.Lock()
	kept := d.kept
	d.kept = nil
	d.mu.Unlock()
	for _, text := range kept {
		d.Notify(text)
	}
}

// DiscordWebhook is the address made from a token ("id/token") or from a whole address, empty when
// it isn't one.
func DiscordWebhook(token string) string {
	token = strings.TrimSpace(token)
	if token != "" && !strings.Contains(token, "://") {
		token = "https://discord.com/api/webhooks/" + token
	}
	if !Webhook(token) || strings.Contains(token, "changeit") {
		return ""
	}
	return token
}

// addresses falls back on the last known ones for the instance, with the error.
func (d *Notifier) addresses(ctx context.Context, projectID int64) (map[string]string, error) {
	if d.Addresses == nil {
		return nil, nil
	}
	found, err := d.Addresses(ctx, projectID)
	if projectID != 0 {
		return found, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err != nil {
		return d.last, err
	}
	d.last = found
	return found, nil
}

// Send gives a message to the queue.
func (d *Notifier) Send(m Message) {
	if d.Enqueue != nil {
		err := d.Enqueue(m)
		if err == nil {
			return
		}
		slog.Warn("a message isn't stored, this process sends it", "error", err)
	}
	d.push(m)
}

func (d *Notifier) push(m Message) {
	select {
	case d.queue <- m:
	default:
		slog.Warn("too many messages, this one is dropped", "title", m.Title)
	}
}

// Deliver sends a stored message. An error is worth another try.
func (d *Notifier) Deliver(ctx context.Context, payload json.RawMessage) error {
	var m Message
	if err := json.Unmarshal(payload, &m); err != nil {
		return err
	}
	return d.send(ctx, m)
}

func (d *Notifier) sendNow(m Message) {
	if err := d.send(context.Background(), m); err != nil {
		slog.Error("a message is lost", "error", err)
	}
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

func (d *Notifier) send(ctx context.Context, m Message) error {
	if m.Chat == "" {
		m.Chat = "discord"
	}
	c := ChatOf(m.Chat)
	addresses, err := d.addresses(ctx, m.ProjectID)
	address := addresses[m.Chat]
	if address == "" || c == nil { // turned off since
		return err
	}
	status, err := d.post(ctx, c, address, m)
	switch {
	case err != nil:
		return err
	case status < 300:
		return nil
	case status != http.StatusTooManyRequests && status < 500:
		slog.Error("a chat refused a message", "chat", m.Chat, "status", status, "project", m.ProjectID)
		return nil // it would again
	}
	return fmt.Errorf("%s answered %d", c.Title, status)
}

// Try sends a message at once and tells what's wrong.
func (d *Notifier) Try(ctx context.Context, m Message) error {
	c := ChatOf(m.Chat)
	addresses, err := d.addresses(ctx, m.ProjectID)
	if err != nil {
		return err
	}
	if c == nil || addresses[m.Chat] == "" {
		return errors.New("these notifications are off")
	}
	status, err := d.post(ctx, c, addresses[m.Chat], m)
	if err == nil && status >= 300 {
		err = fmt.Errorf("%s answered %d", c.Title, status)
	}
	return err
}

func (d *Notifier) post(ctx context.Context, c *Chat, address string, m Message) (int, error) {
	if !c.Valid(address) {
		return 0, errors.New("the address of the webhook is invalid")
	}
	client := d.http
	if c.Slug != "discord" && d.Client != nil {
		client = d.Client(ctx)
	}
	if r := []rune(m.Text); len(r) > maxText {
		m.Text = string(r[:maxText-1]) + "…"
	}
	raw, err := json.Marshal(c.body(m))
	if err != nil {
		return 0, err
	}
	status := 0
	for range 2 {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.address(address), bytes.NewReader(raw))
		if err != nil {
			return 0, errors.New("the address of the webhook is invalid")
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			// The address holds the secret: only the cause is given.
			if e, ok := err.(*url.Error); ok {
				err = e.Err
			}
			return 0, fmt.Errorf("%s can't be reached: %w", c.Title, err)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		_ = resp.Body.Close()
		if status = resp.StatusCode; status < 300 {
			return status, nil
		}
		wait, _ := strconv.ParseFloat(resp.Header.Get("Retry-After"), 64)
		if status != http.StatusTooManyRequests || wait > 10 {
			break
		}
		time.Sleep(time.Duration(max(wait, 1) * float64(time.Second)))
	}
	return status, nil
}

// Webhook reports the address of a Discord webhook.
func Webhook(address string) bool {
	u, err := url.Parse(address)
	return err == nil && u.Scheme == "https" && u.User == nil && (u.Host == "discord.com" || u.Host == "discordapp.com") &&
		strings.HasPrefix(u.Path, "/api/webhooks/") && !strings.Contains(u.Path, "..") && u.RawQuery == "" && u.Fragment == ""
}
