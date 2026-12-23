package webagent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gitness-cli/cmd/ai/agent"
)

type fake struct {
	err  error
	seen []agent.AgentConversationMessage
}

func (f *fake) ProcessConversationWithUsage(m []agent.AgentConversationMessage, _ agent.AgentSettings) (*agent.ConversationResult, error) {
	f.seen = m
	return &agent.ConversationResult{Response: "**ok**", Usage: &agent.TokenUsage{Prompt: 1, Completion: 2, Total: 3}}, f.err
}

func post(h http.Handler, path, body string, headers ...string) (int, map[string]any) {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestAnswer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := &fake{}
	h := handler(p, p)
	code, out := post(h, "/", `{"messages":[{"role":"user","message":"a"},{"role":"assistant","message":"b"}],"message":"c"}`)
	if code != 200 || out["message"] != "**ok**" || out["usage"].(map[string]any)["total"] != 3.0 || len(p.seen) != 3 || p.seen[2].Message != "c" {
		t.Fatalf("%d %v %v", code, out, p.seen)
	}
	if code, _ := post(h, "/", `{}`); code != 400 {
		t.Errorf("no message: %d", code)
	}
	if code, _ := post(h, "/", `{"message":"x"}`, "Content-Type", "text/plain"); code != 415 {
		t.Errorf("text/plain: %d", code)
	}
	p.err = errors.New("no")
	if code, out := post(h, "/", `{"message":"x"}`); code != 500 || out["upstream"] != nil {
		t.Errorf("%d %v", code, out)
	}
	p.err = fmt.Errorf("wrapped: %w", &agent.ProviderError{Message: "limit", HTTPCode: 429, Step: agent.StepModel, Body: "{}", Request: &agent.ReproduceRequest{Method: "POST"}})
	code, out = post(h, "/", `{"message":"x"}`)
	if code != 502 || out["message"] != "wrapped: limit" || out["upstream"].(map[string]any)["http_code"] != 429.0 || out["request"] == nil || out["token_request"] != nil {
		t.Errorf("%d %v", code, out)
	}
}

func TestComment(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var posted []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		posted = append(posted, r.URL.Path+" "+string(b))
	}))
	defer srv.Close()
	t.Setenv("GITNESS_URL", srv.URL)
	t.Setenv("GITNESS_CLI_AI_API_KEY", "key")
	p := &fake{}
	event := func(note, on string) string {
		b, _ := json.Marshal(note)
		return fmt.Sprintf(`{"object_kind":"note","project":{"id":4},%q:{"iid":7,"title":"T"},"user":{"username":"bob"},"object_attributes":{"note":%s}}`, on, b)
	}
	if code, _ := post(handler(p, p), "/gitlab", event("!gitness hi", "issue")); code != 401 {
		t.Fatalf("without the key nor a secret: %d", code)
	}
	t.Setenv("GITNESS_WEBHOOK_SECRET", "s")
	h := handler(p, p)
	if code, _ := post(h, "/gitlab", event("!gitness hi", "issue"), "X-Gitlab-Token", "x"); code != 401 {
		t.Fatalf("wrong secret: %d", code)
	}
	for _, note := range []string{"hello", "!gitnessy hi", "see !gitness", "!gitness a _Answered by gitness_"} {
		if _, out := post(h, "/gitlab", event(note, "issue"), "X-Gitlab-Token", "s"); out["status"] != "ignored" {
			t.Errorf("%q: %v", note, out)
		}
	}
	for _, on := range []string{"issue", "merge_request"} {
		if code, out := post(h, "/gitlab", event("!gitness hi", on), "X-Gitlab-Token", "s"); code != 200 {
			t.Fatalf("%d %v", code, out)
		}
	}
	want := `/api/v4/projects/4/issues/7/notes {"body":"**ok**\n\n_Answered by gitness_"}|/api/v4/projects/4/merge_requests/7/notes {"body":"**ok**\n\n_Answered by gitness_"}`
	if got := strings.Join(posted, "|"); got != want {
		t.Errorf("posted %s", got)
	}
}
