package saml

import (
	"encoding/base64"
	"encoding/xml"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"gitness-api/internal/config"
)

func newKeys(t *testing.T) (*Keys, string) {
	t.Helper()
	key, cert, err := NewKeys("gitness.example.com")
	if err != nil {
		t.Fatal(err)
	}
	k, err := ReadKeys(key, cert)
	if err != nil {
		t.Fatal(err)
	}
	return k, cert
}

var field = regexp.MustCompile(`name="(\w+)" value="([^"]*)"`)

// One gitness signs in with another: what one writes, the other reads.
func TestSignIn(t *testing.T) {
	const idpURL, spURL = "https://idp.example.com", "https://gitness.example.com"
	idpKeys, idpCert := newKeys(t)
	spKeys, _ := newKeys(t)
	conf := config.SAMLProvider{EntityID: idpURL + IdentityMetadataPath, SSOURL: idpURL + IdentityLoginPath, Certificate: idpCert, Issuer: spURL, NameIDFormat: "persistent", GroupsAttribute: "groups", Groups: []string{"team"}}
	sp, err := NewProvider(conf, spURL)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := xml.Marshal(sp.Describe(spKeys))
	if err != nil {
		t.Fatal(err)
	}
	app, err := ReadApplication(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if app.EntityID != spURL || app.ACSURL != spURL+callbackPath || app.NameID != "persistent" || app.Certificate == "" {
		t.Fatalf("%+v", app)
	}
	idp := NewIdentityProvider(idpURL, idpKeys, func(id string) (*Application, error) {
		if id != app.EntityID {
			return nil, nil
		}
		return app, nil
	})
	login := func() (url.Values, string) {
		at, id, err := sp.LoginURL(t.Context(), spKeys, "relay")
		if err != nil {
			t.Fatal(err)
		}
		q, err := idp.Read(httptest.NewRequest("GET", at, nil))
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		who := Person{ID: "7", Username: "ann", Name: "Ann Lee", Email: "ann@example.com", Groups: []string{"team", "team/apps"}}
		if err := idp.Answer(w, httptest.NewRequest("GET", at, nil), q, who); err != nil {
			t.Fatal(err)
		}
		form := url.Values{}
		for _, m := range field.FindAllStringSubmatch(w.Body.String(), -1) {
			form.Set(m[1], strings.NewReplacer("&#43;", "+", "&#34;", `"`).Replace(m[2]))
		}
		return form, id
	}
	post := func(form url.Values) *http.Request {
		r := httptest.NewRequest("POST", spURL+callbackPath, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		return r
	}

	form, id := login()
	if form.Get("RelayState") != "relay" {
		t.Errorf("relay state: %q", form.Get("RelayState"))
	}
	xmlText, err := base64.StdEncoding.DecodeString(form.Get("SAMLResponse"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(xmlText), "ann@example.com") {
		t.Error("the assertion isn't encrypted")
	}
	got, err := sp.Check(t.Context(), spKeys, post(form), id)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Identity{Subject: "7", Email: "ann@example.com", Username: "ann", Name: "Ann Lee"}); *got != want {
		t.Errorf("%+v", got)
	}
	if _, err := sp.Check(t.Context(), spKeys, post(form), "id-other"); err == nil {
		t.Error("the answer to another request is accepted")
	}

	// Without encryption, the signature still protects the content.
	app.Certificate = ""
	form, id = login()
	xmlText, _ = base64.StdEncoding.DecodeString(form.Get("SAMLResponse"))
	changed := strings.ReplaceAll(string(xmlText), "ann@example.com", "bob@example.com")
	if changed == string(xmlText) {
		t.Fatal("the address isn't in the answer")
	}
	form.Set("SAMLResponse", base64.StdEncoding.EncodeToString([]byte(changed)))
	if _, err := sp.Check(t.Context(), spKeys, post(form), id); err == nil {
		t.Error("a changed answer is accepted")
	}

	sp.conf.Groups = []string{"other"}
	form, id = login()
	if _, err := sp.Check(t.Context(), spKeys, post(form), id); !errors.Is(err, ErrGroup) {
		t.Errorf("group: %v", err)
	}

	// An application which doesn't want anything to be shown.
	at, _, err := sp.LoginURL(t.Context(), spKeys, "relay")
	if err != nil {
		t.Fatal(err)
	}
	q, err := idp.Read(httptest.NewRequest("GET", at, nil))
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if err := idp.Refuse(w, httptest.NewRequest("GET", at, nil), q); err != nil {
		t.Fatal(err)
	}
	m := field.FindStringSubmatch(w.Body.String())
	if xmlText, _ = base64.StdEncoding.DecodeString(strings.ReplaceAll(m[2], "&#43;", "+")); !strings.Contains(string(xmlText), "status:NoPassive") || strings.Contains(string(xmlText), "Assertion ") {
		t.Errorf("refusal: %s", xmlText)
	}

	app.EntityID = "https://other.example.com"
	if at, _, err = sp.LoginURL(t.Context(), spKeys, "relay"); err != nil {
		t.Fatal(err)
	}
	if _, err := idp.Read(httptest.NewRequest("GET", at, nil)); !errors.Is(err, ErrUnknown) {
		t.Errorf("unknown application: %v", err)
	}
}
