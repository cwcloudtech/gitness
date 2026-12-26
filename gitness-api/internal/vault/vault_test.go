package vault

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParsePath(t *testing.T) {
	for in, want := range map[string]Path{
		"/secrets/team/shop:access_key": {"secrets/team/shop", "access_key"},
		"/kv/a:b.c-d":                   {"kv/a", "b.c-d"},
		"secrets/team/shop:access_key":  {},
		"/secrets/team/shop":            {},
		"/secrets/team/shop:":           {},
		"/secrets//shop:a":              {},
		"/secrets/../sys/raw:a":         {},
		"/secrets/shop/:a":              {},
		"/secrets/shop:a:b":             {},
		"/secrets/shop:a\nb":            {},
		"":                              {},
	} {
		got, err := ParsePath(in)
		if got != want || (err == nil) != (want != Path{}) {
			t.Errorf("%q: %v, %v", in, got, err)
		}
	}
}

func TestRead(t *testing.T) {
	answers := map[string]string{
		"/v1/kv1/team/shop":                        `{"data":{"key":"one","port":12345678901234567890,"list":["a"]}}`,
		"/v1/sys/internal/ui/mounts/kv2/shop":      `{"data":{"path":"kv2/","options":{"version":"2"}}}`,
		"/v1/kv2/data/shop":                        `{"data":{"data":{"key":"two"},"metadata":{"version":3}}}`,
		"/v1/sys/internal/ui/mounts/kv1/nothing":   `{"data":{"path":"kv1/","options":{"version":"1"}}}`,
		"/v1/sys/internal/ui/mounts/kv2/data/gone": `{"data":{"path":"kv2/","options":{"version":"2"}}}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Vault-Token") != "t" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		body, ok := answers[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			body = `{"errors":[]}`
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	for _, x := range []struct{ path, entry, want string }{
		{"kv1/team/shop", "key", "one"},
		{"kv1/team/shop", "port", "12345678901234567890"},
		{"kv1/team/shop", "list", `["a"]`},
		{"kv1/team/shop", "none", ""},
		{"kv2/shop", "key", "two"},
		{"kv2/data/shop", "key", "two"},
		{"kv1/nothing", "key", ""},
		{"kv2/data/gone", "key", ""},
	} {
		got := ""
		data, err := New(srv.URL, "t", false).Read(context.Background(), x.path)
		if err == nil {
			got, err = Text(data, x.entry)
		}
		if got != x.want || (err != nil) != (x.want == "") {
			t.Errorf("%s:%s: %q, %v", x.path, x.entry, got, err)
		}
	}
	if _, err := New(srv.URL, "bad", false).Read(context.Background(), "kv1/team/shop"); err == nil || err.Error() != "Vault refuses the token (403)" {
		t.Error(err)
	}
}
