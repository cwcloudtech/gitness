package httpx

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

// JSON is read without its type, or with the one of a form, as curl -d sends it. The routes of GitLab don't change.
func TestReadParamsType(t *testing.T) {
	const form = "application/x-www-form-urlencoded"
	for _, x := range []struct {
		path, ct, body string
		want           Params
		fails          bool
	}{
		{"/v1/backup", "application/json", `{"a": "1"}`, Params{"a": "1"}, false},
		{"/v1/backup", form, `{"a": "1", "b": "x&y=z"}`, Params{"a": "1", "b": "x&y=z"}, false},
		{"/v1/backup", form + "; charset=utf-8", "\n {\"a\": \"1\"}", Params{"a": "1"}, false},
		{"/v1/backup", "", `{"a": "1"}`, Params{"a": "1"}, false},
		{"/v1/backup", form, "a=1&b=%7B2", Params{"a": "1", "b": "{2"}, false},
		{"/v1/backup", form, " a=1", Params{" a": "1"}, false},
		{"/v1/backup", form, `{"a": `, nil, true},
		{"/v1/backup", form, "", Params{}, false},
		{"/v1/backup", "", "", Params{}, false},
		{"/v1/backup", "", "{ a file", Params{}, false},
		{"/v1/backup", "text/plain", `{"a": "1"}`, Params{}, false},
		{"/api/v4/projects", form, `{"a":1}`, Params{`{"a":1}`: ""}, false},
		{"/api/v4/projects", form, "a=1", Params{"a": "1"}, false},
		{"/api/v4/projects", "", `{"a": "1"}`, Params{}, false},
		{"/api/v4/projects", "application/json", `{"a": "1"}`, Params{"a": "1"}, false},
	} {
		r := httptest.NewRequest("POST", x.path, strings.NewReader(x.body))
		if x.ct != "" {
			r.Header.Set("Content-Type", x.ct)
		}
		p, err := ReadParams(r)
		if (err != nil) != x.fails || len(p) != len(x.want) {
			t.Errorf("%q %q: %v %v", x.ct, x.body, p, err)
		}
		for k, v := range x.want {
			if p.Str(k) != v {
				t.Errorf("%q %q: %v", x.ct, x.body, p)
			}
		}
		if left, _ := io.ReadAll(r.Body); (x.ct == "" || x.ct == "text/plain") && string(left) != x.body {
			t.Errorf("%q: the raw body is now %q", x.body, left)
		}
	}
}
