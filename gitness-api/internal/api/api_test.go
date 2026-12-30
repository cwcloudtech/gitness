package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gitness-api/internal/core"
	"gitness-api/internal/httpx"
)

// The chats of the instance get the cause of a 500, the client only its identifier.
func TestServerError(t *testing.T) {
	var told []string
	s := &API{App: &core.App{Notify: func(text string) { told = append(told, text) }}}
	why := "failed to connect to `user=gitlab database=gitlab`: 10.0.0.1:5432: connection refused"
	w := httptest.NewRecorder()
	w.Header().Set("X-Cid", "710798fec9ee76d4")
	httpx.Adapt(func(*C) error { return errors.New(why) }, s.serverError)(w, httptest.NewRequest(http.MethodGet, "/api/v4/projects/1/repository/tree", nil))
	if want := "[ERROR] :fire: 500 on GET /api/v4/projects/1/repository/tree, cid = 710798fec9ee76d4: " + why; len(told) != 1 || told[0] != want {
		t.Errorf("%q, want %q", told, want)
	}
	if body := w.Body.String(); w.Code != 500 || strings.Contains(body, "connect") || !strings.Contains(body, "710798fec9ee76d4") {
		t.Errorf("%d %s", w.Code, body)
	}
}

func TestReason(t *testing.T) {
	for text, want := range map[string]string{
		"a\n\tb  c": "a b c",
		"fatal: unable to access 'https://ann:s3cret@git.example.com/a/b.git/': 403":      "fatal: unable to access 'https://***@git.example.com/a/b.git/': 403",
		`Get "https://ann:p@ss@x.example.com?X-Amz-Signature=abc": EOF`:                   `Get "https://***@x.example.com?***": EOF`,
		"dial postgres://gitlab:pw@10.0.0.1:5432/gitlab, https://example.com/a@b is fine": "dial postgres://***@10.0.0.1:5432/gitlab, https://example.com/a@b is fine",
		strings.Repeat("é", maxReason+1):                                                  strings.Repeat("é", maxReason-1) + "…",
	} {
		if got := reason(errors.New(text)); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
