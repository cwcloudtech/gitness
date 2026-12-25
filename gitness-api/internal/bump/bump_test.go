package bump

import (
	"strings"
	"testing"
)

func TestSetTags(t *testing.T) {
	for name, c := range map[string]struct {
		in, tags, want, err string
	}{
		"the rest is untouched": {"---\n# é: the images\napp_api_image_tag:   \"1.0\"  # prod\nother: 1.0\n\napp_ui_image_tag: 1.0\n", "app_api_image_tag app_ui_image_tag",
			"---\n# é: the images\napp_api_image_tag:   \"2.0\"  # prod\nother: 1.0\n\napp_ui_image_tag: \"2.0\"\n", ""},
		"added":                     {"a: 1", "tag b", "a: 1\ntag: \"2.0\"\nb: \"2.0\"\n", ""},
		"an empty file":             {"", "tag", "tag: \"2.0\"\n", ""},
		"without a value":           {"tag:\nb: 1\n", "tag", "tag: \"2.0\"\nb: 1\n", ""},
		"a null, a comment":         {"tag: ~ # c\nb: # d\n", "tag b", "tag: \"2.0\" # c\nb: \"2.0\" # d\n", ""},
		"a path":                    {"image:\n  api: 'ce-''1'\n  ui: \"a\\\"b\" # x\n", "image.api image.ui", "image:\n  api: \"2.0\"\n  ui: \"2.0\" # x\n", ""},
		"a name with a dot":         {"image.api: 1\nimage:\n  api: 1\n", "image.api", "image.api: \"2.0\"\nimage:\n  api: 1\n", ""},
		"every document":            {"tag: 1\n---\nx: 1\n---\ntag: 1\n", "tag", "tag: \"2.0\"\n---\nx: 1\n---\ntag: \"2.0\"\n", ""},
		"after accents":             {"{é: \"éé\", tag: 1}\n", "tag", "{é: \"éé\", tag: \"2.0\"}\n", ""},
		"json":                      {"{\"a\": {\"tag\": \"1\"}}", "a.tag", "{\"a\": {\"tag\": \"2.0\"}}", ""},
		"windows lines":             {"a: 1\r\ntag: 1\r\n", "tag", "a: 1\r\ntag: \"2.0\"\r\n", ""},
		"ansible's own types":       {"p: !vault |\n  abc\ntag: 1\n", "tag", "p: !vault |\n  abc\ntag: \"2.0\"\n", ""},
		"twice the same tag":        {"tag: 1\n", "tag tag", "tag: \"2.0\"\n", ""},
		"a path which is missing":   {"image:\n  ui: 1\n", "image.api", "", "image.api isn't in the file"},
		"a map":                     {"image:\n  ui: 1\n", "image", "", "image isn't a single value"},
		"many lines":                {"tag: |\n  a\n", "tag", "", "can't be changed"},
		"an anchor":                 {"tag: &a 1\nb: *a\n", "tag", "", "can't be changed"},
		"missing in many documents": {"a: 1\n---\nb: 1\n", "tag", "", "isn't in the file"},
		"not a yaml file":           {"a: {{ b }}\n  c", "tag", "", "yaml"},
	} {
		got, err := SetTags([]byte(c.in), strings.Fields(c.tags), "2.0")
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: error %v, want %q", name, err, c.err)
			}
			continue
		}
		if err != nil || string(got) != c.want {
			t.Errorf("%s: %q, %v, want %q", name, got, err, c.want)
		}
	}
}

func TestAddress(t *testing.T) {
	for in, want := range map[string]string{
		"https://$$CREDS@git.example.com/a/b.git": "https://$$CREDS@git.example.com/a/b.git",
		" https://git.example.com:8443/a/b.git ":  "https://$$CREDS@git.example.com:8443/a/b.git",
		"HTTPS://git.example.com/a/b":             "https://$$CREDS@git.example.com/a/b",
		"https://me:secret@git.example.com/a.git": "",
		"https://$$CREDS@a@git.example.com/a.git": "",
		"https://git.example.com/$$CREDS/a.git":   "",
		"git@git.example.com:a/b.git":             "",
		"ext::sh -c id":                           "",
		"file:///etc":                             "",
		"https://git.example.com/":                "",
		"":                                        "",
	} {
		if got, err := Address(in, false); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q, %v, want %q", in, got, err, want)
		}
	}
}

func TestAddressOfServer(t *testing.T) {
	if got, err := Address("https://scion.example.com", true); got != "https://$$CREDS@scion.example.com" || err != nil {
		t.Errorf("%q, %v", got, err)
	}
}

func TestCredentials(t *testing.T) {
	for value, want := range map[string][2]string{
		"me:tok\n": {"me", "tok"}, "me%40x:a%2Fb:c": {"me@x", "a/b:c"}, "me:50%": {"me", "50%"},
		"tok": {}, "": {}, ":tok": {}, "me:": {}, "me: tok": {}, "a b:tok": {}, "me:tok\nme:tok": {},
	} {
		if user, password, ok := Credentials(value); user != want[0] || password != want[1] || ok != (want[0] != "") {
			t.Errorf("%q: %q %q %v, want %q", value, user, password, ok, want)
		}
	}
	if got := Link("https://$$CREDS@h/a.git"); got != "https://h/a.git" {
		t.Error(got)
	}
}

func TestMigration(t *testing.T) {
	for name, want := range map[string]string{
		"V12__users.sql": "V12", "V1_2.3__a.sql": "V1_2.3", "U12__users.sql": "U12", "V1__a.sql.conf": "V1",
		"R__views.sql": "", "beforeMigrate.sql": "", "V12_users.sql": "", "V12__users.txt": "", "v12__users.sql": "", "init.sql": "",
	} {
		if got := Migration(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

func TestVersion(t *testing.T) {
	for in, want := range map[string]string{"1.2.3\n": "1.2.3", "\n v2.0-rc.1 \nnotes": "v2.0-rc.1", "": "", "my version": "", "$(id)": "", "\"1\"": ""} {
		if got, err := Version([]byte(in)); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q, %v, want %q", in, got, err, want)
		}
	}
}
