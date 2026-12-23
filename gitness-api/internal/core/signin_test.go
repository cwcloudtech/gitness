package core

import "testing"

func TestEmailAllowed(t *testing.T) {
	allow := SignInSettings{DomainAllowlist: []string{"example.com", "*.example.org"}, DomainDenylistEnabled: true, DomainDenylist: []string{"example.com"}}
	deny := SignInSettings{DomainDenylistEnabled: true, DomainDenylist: []string{"*.evil.org"}, EmailRestrictionsEnabled: true, EmailRestrictions: `\+`}
	off := SignInSettings{DomainDenylist: []string{"example.com"}, EmailRestrictions: `\+`}
	for _, c := range []struct {
		s     SignInSettings
		email string
		want  bool
	}{
		{allow, "a@example.com", true}, {allow, "a@EXAMPLE.com", true}, {allow, "a@x.example.org", true}, {allow, "a@example.org", false}, {allow, "a@example.com.evil.org", false},
		{allow, "a@exampleXcom", false}, {allow, "a@evil.org@example.com", false},
		{deny, "a@x.evil.org", false}, {deny, "a@evil.org", true}, {deny, "a+b@example.com", false}, {off, "a+b@example.com", true},
	} {
		if got, err := c.s.EmailAllowed(c.email); got != c.want || err != nil {
			t.Errorf("%s: %v, %v", c.email, got, err)
		}
	}
	if ok, err := (&SignInSettings{EmailRestrictionsEnabled: true, EmailRestrictions: "("}).EmailAllowed("a@b.c"); ok || err == nil {
		t.Error("an invalid pattern lets everyone in")
	}
}

func TestExternal(t *testing.T) {
	s := SignInSettings{UserDefaultExternal: true, UserDefaultInternalRegex: `@corp\.example$`}
	for email, want := range map[string]bool{"a@CORP.example": false, "a@example.com": true} {
		if got, _ := s.External(email); got != want {
			t.Errorf("%s: %v", email, got)
		}
	}
}

func TestSetupMayCall(t *testing.T) {
	for path, want := range map[string]bool{"/v1/session": true, "/v1/mfa": true, "/v1/mfa/3/confirm": true, "/v1/sessions": false, "/v1/mfax": false, "/v1/admin/users/1/mfa": false, "/api/v4/user": false, "/v1/user/password": false} {
		if setupMayCall(path) != want {
			t.Error(path)
		}
	}
}
