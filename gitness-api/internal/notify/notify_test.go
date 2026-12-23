package notify

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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

func TestSendRetriesOnce(t *testing.T) {
	calls, body := 0, map[string][]map[string]string{}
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
	d := New("token")
	d.base = srv.URL + "/"
	if err := d.Deliver(t.Context(), json.RawMessage(`{"title":"ERROR :fire:","text":"500"}`)); err != nil {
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
	d := New("secret-token")
	d.base = srv.URL + "/"
	for s, retried := range map[int]bool{204: false, 404: false, 500: true} {
		status = s
		if err := d.Deliver(t.Context(), json.RawMessage(`{"text":"x"}`)); (err != nil) != retried {
			t.Errorf("%d: %v", s, err)
		}
	}
	srv.Close()
	if err := d.Deliver(t.Context(), json.RawMessage(`{"text":"x"}`)); err == nil || strings.Contains(err.Error(), "secret-token") {
		t.Errorf("unreachable: %v", err)
	}
}

func TestSendFallsBack(t *testing.T) {
	d, stored := New("token"), []Message{}
	d.Enqueue = func(m Message) error { stored = append(stored, m); return nil }
	d.Notify("[AI] :robot: hello")
	if len(stored) != 1 || len(d.queue) != 0 || stored[0] != (Message{Title: "AI :robot:", Text: "hello"}) {
		t.Errorf("%v, %d here", stored, len(d.queue))
	}
	d.Enqueue = func(Message) error { return errors.New("no database") }
	d.Notify("[ERROR] :fire: 500")
	if len(d.queue) != 1 {
		t.Error("the alert is lost")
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
