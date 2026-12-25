package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSplit(t *testing.T) {
	for text, want := range map[string][2]string{
		"[ERROR] :fire: 500 on GET /x": {"ERROR :fire:", "500 on GET /x"}, "[AI] a: b": {"AI", "a: b"},
		"[AI] : not an emoji: b": {"AI", ": not an emoji: b"}, "no tag": {"", "no tag"},
	} {
		if title, body := split(text); [2]string{title, body} != want {
			t.Errorf("%q = %q, %q", text, title, body)
		}
	}
}

// local sends the messages to a server of the test. Slack's address can be anywhere.
func local(srv *httptest.Server) *Notifier {
	d := New()
	d.Addresses = func(context.Context, int64) (map[string]string, error) {
		return map[string]string{"slack": srv.URL + "/secret-token"}, nil
	}
	return d
}

func TestSendRetriesOnce(t *testing.T) {
	calls, body := 0, map[string][]map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls++; calls == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
	}))
	defer srv.Close()
	if err := local(srv).Deliver(t.Context(), json.RawMessage(`{"chat":"slack","title":"ERROR :fire:","text":"500"}`)); err != nil {
		t.Fatal(err)
	}
	if a := body["attachments"]; calls != 2 || len(a) != 1 || a[0]["title"] != "ERROR :fire:" || a[0]["text"] != "500" || a[0]["color"] != blue {
		t.Errorf("%d calls, %v", calls, body)
	}
}

func TestDeliver(t *testing.T) {
	status := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	defer srv.Close()
	d := local(srv)
	for s, retried := range map[int]bool{204: false, 404: false, 500: true} {
		status = s
		if err := d.Deliver(t.Context(), json.RawMessage(`{"chat":"slack","text":"x"}`)); (err != nil) != retried {
			t.Errorf("%d: %v", s, err)
		}
	}
	status = 404
	if d.Try(t.Context(), Message{Chat: "slack"}) == nil || d.Try(t.Context(), Message{Chat: "discord"}) == nil {
		t.Error("the test of a chat hides what's wrong")
	}
	srv.Close()
	if err := d.Deliver(t.Context(), json.RawMessage(`{"chat":"slack","text":"x"}`)); err == nil || strings.Contains(err.Error(), "secret-token") {
		t.Errorf("unreachable: %v", err)
	}
}

func TestNotify(t *testing.T) {
	d, stored := New(), []Message{}
	addresses, down := map[string]string{"slack": "https://x", "discord": "https://y"}, error(nil)
	d.Addresses = func(_ context.Context, projectID int64) (map[string]string, error) {
		if projectID != 0 {
			t.Errorf("a notice for the project %d", projectID)
		}
		return addresses, down
	}
	d.Enqueue = func(m Message) error { stored = append(stored, m); return down }
	d.Notify("[AI] :robot: hello")
	if len(stored) != 2 || len(d.queue) != 0 || stored[0] != (Message{Chat: "discord", Title: "AI :robot:", Text: "hello"}) || stored[1].Chat != "slack" {
		t.Errorf("%v, %d here", stored, len(d.queue))
	}
	// The alert about the database goes to the last known chats.
	addresses, down = nil, errors.New("no database")
	d.Notify("[ERROR] :fire: 500")
	if len(d.queue) != 2 {
		t.Error("the alert is lost")
	}
	down = nil
	d.Notify("[AI] :robot: nobody listens")
	if len(stored) != 2 || len(d.queue) != 2 {
		t.Error("a notice without a chat")
	}
}

// The notices sent before the chats can be read reach them all later.
func TestNotifyEarly(t *testing.T) {
	d, stored, tries := New(), make(chan Message, 10), atomic.Int32{}
	d.Addresses = func(context.Context, int64) (map[string]string, error) {
		if tries.Add(1) <= 2 {
			return nil, errors.New("the database isn't ready")
		}
		return map[string]string{"slack": "https://x", "pumble": "https://y"}, nil
	}
	d.Enqueue = func(m Message) error { stored <- m; return nil }
	d.Notify("[START] :rocket: one")
	d.Notify("[ERROR] :fire: two")
	for _, want := range []string{"pumble one", "slack one", "pumble two", "slack two"} {
		select {
		case m := <-stored:
			if m.Chat+" "+m.Text != want {
				t.Errorf("%v, not %s", m, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s is lost", want)
		}
	}
}

func TestDiscordWebhook(t *testing.T) {
	const whole = "https://discord.com/api/webhooks/1/abc"
	for token, want := range map[string]string{"1/abc": whole, " 1/abc\n": whole, whole: whole, "": "", "changeit": "", "../../x": "", "https://example.com/api/webhooks/1/abc": ""} {
		if got := DiscordWebhook(token); got != want {
			t.Errorf("%q: %q", token, got)
		}
	}
}

func TestChats(t *testing.T) {
	x := Message{Title: "a/b", Text: ":x: Ann & co: [#9](http://x/9)\n@here <!channel>"}
	for slug, want := range map[string]string{
		"discord":         `{"attachments":[{"color":"#95C8F3","text":":x: Ann & co: [#9](http://x/9)\n@here <!channel>","title":"a/b"}]}`,
		"slack":           `{"attachments":[{"color":"#95C8F3","fallback":":x: Ann &amp; co: <http://x/9|#9>\n@here &lt;!channel&gt;","mrkdwn_in":["text"],"text":":x: Ann &amp; co: <http://x/9|#9>\n@here &lt;!channel&gt;","title":"a/b"}]}`,
		"microsoft-teams": `{"attachments":[{"content":{"body":[{"size":"medium","text":"a/b","type":"TextBlock","weight":"bolder","wrap":true},{"text":"❌ Ann & co: [#9](http://x/9)\n\n@here <!channel>","type":"TextBlock","wrap":true}],"msteams":{"width":"Full"},"type":"AdaptiveCard","version":"1.0"},"contentType":"application/vnd.microsoft.card.adaptive"}],"type":"message"}`,
		"hangouts-chat":   `{"text":"*a/b*\n❌ Ann &amp; co: <http://x/9|#9>\n@here &lt;!channel&gt;"}`,
		"webex-teams":     `{"markdown":"**a/b**  \n❌ Ann & co: [#9](http://x/9)  \n@` + "\u200b" + `here <!channel>"}`,
	} {
		var b strings.Builder
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(false)
		_ = e.Encode(ChatOf(slug).body(x))
		if got := strings.TrimSpace(b.String()); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", slug, got, want)
		}
	}
	for address, want := range map[string]bool{"https://hooks.slack.com/services/x": true, "ftp://x/y": false, "https://u:p@x/y": false, "https://": false, "javascript:alert(1)": false} {
		if ChatOf("slack").Valid(address) != want {
			t.Errorf("%q", address)
		}
	}
	// A notice without a picture would show the name of its emoji.
	for name, picture := range pictures {
		if !short.MatchString(name) || picture == "" {
			t.Errorf("%q", name)
		}
	}
}

func TestWebhook(t *testing.T) {
	for address, want := range map[string]bool{
		"https://discord.com/api/webhooks/1/abc": true, "https://discordapp.com/api/webhooks/1/abc/slack": true,
		"http://discord.com/api/webhooks/1/abc": false, "https://discord.com.evil.org/api/webhooks/1/a": false, "https://discord.com@evil.org/api/webhooks/1/a": false,
		"https://x@discord.com/api/webhooks/1/a": false, "https://discord.com/api/webhooks/../x": false, "https://10.0.0.1/api/webhooks/1/a": false, "": false,
	} {
		if Webhook(address) != want {
			t.Errorf("%q", address)
		}
	}
}

func TestProject(t *testing.T) {
	project := map[string]any{"path_with_namespace": "a/b", "web_url": "http://x/a/b"}
	for want, payload := range map[string]map[string]any{
		":arrow_up: Ann pushed 1 commit(s) to [main](http://x/a/b/-/commits/main)\n[12345678](u) Fix (x)": {"object_kind": "push", "ref": "refs/heads/main", "before": "1", "after": "2", "user_name": "Ann", "total_commits_count": 1,
			"project": project, "commits": []map[string]any{{"id": "123456789", "title": "Fix [x]", "url": "u"}}},
		":wastebasket: Ann removed the tag v1": {"object_kind": "tag_push", "ref": "refs/tags/v1", "before": "1", "after": "000", "user_name": "Ann", "project": project},
		":ticket: Ann closed the issue [#3 Bug](u)": {"object_kind": "issue", "user": map[string]any{"name": "Ann"}, "project": project,
			"object_attributes": map[string]any{"iid": 3, "title": "Bug", "url": "u", "action": "close"}},
		":x: Pipeline [#9](http://x/a/b/-/pipelines/9) on main: failed": {"object_kind": "pipeline", "project": project, "object_attributes": map[string]any{"id": 9, "ref": "main", "status": "failed"}},
		"": {"object_kind": "pipeline", "project": project, "object_attributes": map[string]any{"id": 9, "ref": "main", "status": "running"}},
	} {
		if _, got := Project(payload); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
