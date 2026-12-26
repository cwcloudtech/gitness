package api

import "testing"

func TestRedirectAllowed(t *testing.T) {
	const registered = "https://wiki.example.com/callback\nhttps://a.example.com/cb?x=1\nhttp://127.0.0.1/done\ncom.example.app:/cb"
	for asked, want := range map[string]bool{
		"https://wiki.example.com/callback":           true,
		"https://wiki.example.com/callback?next=1":    true,
		"https://wiki.example.com/callback/":          false,
		"https://wiki.example.com/callback#x":         false,
		"https://wiki.example.com.evil.test/callback": false,
		"https://wiki.example.com@evil.test/callback": false,
		"http://wiki.example.com/callback":            false,
		"https://wiki.example.com:8443/callback":      false,
		"https://wiki.example.com/x/../callback":      false,
		"https://a.example.com/cb?x=1":                true,
		"https://a.example.com/cb?x=2":                false,
		"https://a.example.com/cb":                    false,
		"http://127.0.0.1:53121/done":                 true,
		"http://127.0.0.2:53121/done":                 false,
		"com.example.app:/cb":                         true,
		"javascript:alert(1)":                         false,
		"":                                            false,
	} {
		if got := redirectAllowed(asked, registered); got != want {
			t.Errorf("%q: %v", asked, got)
		}
	}
}

// The example of RFC 7636, appendix B.
func TestPKCE(t *testing.T) {
	const verifier, challenge = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk", "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	for _, c := range []struct {
		challenge, method, verifier string
		want                        bool
	}{
		{challenge, "S256", verifier, true},
		{challenge, "S256", verifier + "x", false},
		{challenge, "S256", "", false},
		{challenge, "plain", verifier, false},
		{verifier, "plain", verifier, true},
		{"", "plain", "", true},
		{"", "plain", verifier, false},
	} {
		if got := pkceMatches(c.challenge, c.method, c.verifier); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}
