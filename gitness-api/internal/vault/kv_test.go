package vault

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPlace(t *testing.T) {
	for in, want := range map[string]string{"": "", "/": "", "/secrets/": "secrets", "/secrets/team/shop": "secrets/team/shop", "kv/a:b": "kv/a:b"} {
		if got, err := Place(in); got != want || err != nil {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"/a//b", "/a/../b", "/a/./b", "/a/ b", "/a\nb"} {
		if got, err := Place(in); err == nil {
			t.Errorf("%q: %q", in, got)
		}
	}
}

// fake is a Vault with a secret of version 3 in kv2, whose token "once" unwraps one time.
func fake(t *testing.T) (c *Client, sent *map[string]any) {
	sent = &map[string]any{}
	used := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		say := func(status int, body string) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/sys/internal/ui/mounts":
			say(200, `{"data":{"secret":{"kv2/":{"type":"kv","options":{"version":"2"}},"sys/":{"type":"system"},"old/":{"type":"generic"}}}}`)
		case "GET /v1/sys/internal/ui/mounts/kv2/shop", "GET /v1/sys/internal/ui/mounts/kv2":
			say(200, `{"data":{"path":"kv2/","type":"kv","options":{"version":"2"}}}`)
		case "GET /v1/sys/internal/ui/mounts/sys/policy":
			say(200, `{"data":{"path":"sys/","type":"system"}}`)
		case "GET /v1/kv2/data/shop":
			say(200, `{"data":{"data":{"key":"one","port":12345678901234567890},"metadata":{"version":3,"created_time":"2026-12-26T08:00:00Z"}}}`)
		case "LIST /v1/kv2/metadata/":
			say(200, `{"data":{"keys":["a","shop","team/"]}}`)
		case "POST /v1/kv2/data/shop":
			_ = json.NewDecoder(r.Body).Decode(sent)
			if (*sent)["data"].(map[string]any)["key"] == "late" {
				say(400, `{"errors":["check-and-set parameter did not match the current version"]}`)
				return
			}
			say(200, `{"data":{"version":4}}`)
		case "POST /v1/sys/wrapping/unwrap":
			if r.Header.Get("X-Vault-Token") != "hvs.once" || used {
				say(400, `{"errors":["wrapping token is not valid or does not exist"]}`)
				return
			}
			used = true
			say(200, `{"data":{"a":"b"}}`)
		default:
			say(404, `{"errors":[]}`)
		}
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, "t", false), sent
}

func TestBrowse(t *testing.T) {
	c, _ := fake(t)
	for path, want := range map[string][]string{"": {"/kv2/", "/old/"}, "kv2": {"/kv2/team/", "/kv2/a", "/kv2/shop"}, "kv2/shop": {}} {
		list, err := c.Browse(context.Background(), path)
		if err != nil || len(list) != len(want) {
			t.Fatalf("%q: %v, %v", path, list, err)
		}
		for i := range want {
			if list[i].Path != want[i] || list[i].Folder != (want[i][len(want[i])-1] == '/') {
				t.Errorf("%q: %+v instead of %s", path, list[i], want[i])
			}
		}
	}
	if _, err := c.Open(context.Background(), "sys/policy"); !errors.Is(err, errKV) {
		t.Error("out of the KV engines:", err)
	}
}

func TestSave(t *testing.T) {
	ctx := context.Background()
	c, sent := fake(t)
	if _, err := c.Save(ctx, "kv2/shop", []Entry{{Key: "new", Value: "[1]", JSON: true}}, []string{"key"}, false); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(*sent)
	if want := `{"data":{"new":[1],"port":12345678901234567000},"options":{"cas":3}}`; string(raw) != want { // read here as a float
		t.Errorf("%s instead of %s", raw, want)
	}
	for name, x := range map[string]struct {
		set    []Entry
		remove []string
		create bool
		want   error
	}{
		"exists":  {[]Entry{{Key: "a"}}, nil, true, ErrExists},
		"empty":   {nil, []string{"key", "port"}, false, ErrEmpty},
		"changed": {[]Entry{{Key: "key", Value: "late"}}, nil, false, ErrChanged},
	} {
		if _, err := c.Save(ctx, "kv2/shop", x.set, x.remove, x.create); !errors.Is(err, x.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnwrap(t *testing.T) {
	c, _ := fake(t)
	if list, err := c.Unwrap(context.Background(), "hvs.once"); err != nil || len(list) != 1 || list[0] != (Entry{Key: "a", Value: "b"}) {
		t.Error(list, err)
	}
	for _, token := range []string{"hvs.once", "a\nb", ""} {
		if _, err := c.Unwrap(context.Background(), token); !errors.Is(err, ErrWrap) {
			t.Errorf("%q: %v", token, err)
		}
	}
}
