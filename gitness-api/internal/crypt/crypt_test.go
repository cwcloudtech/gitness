package crypt

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// testdata/ruby.json was written by Ruby's OpenSSL with the calls GitLab makes
// (CryptoHelper, attr_encrypted and encryptor).
func TestReadsAndWritesWhatRubyWrites(t *testing.T) {
	raw, err := os.ReadFile("testdata/ruby.json")
	if err != nil {
		t.Fatal(err)
	}
	var want struct{ Token, Digest, Value, IV, Salt, Plain string }
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	b := New(strings.Repeat("0123456789abcdef", 8))
	const token = "glrt-abcdefghij0123456789"
	if got := b.EncryptToken(token); got != want.Token {
		t.Errorf("EncryptToken = %q, want %q", got, want.Token)
	}
	if got := b.Digest(token); got != want.Digest {
		t.Errorf("Digest = %q, want %q", got, want.Digest)
	}
	for _, stored := range []string{want.Token, b.EncryptTokenLegacy(token)} {
		if got, err := b.DecryptToken(stored); err != nil || got != token {
			t.Errorf("DecryptToken(%q) = %q, %v", stored, got, err)
		}
	}
	if got, err := b.OpenSalted(want.Value, want.IV, want.Salt); err != nil || got != want.Plain {
		t.Errorf("OpenSalted = %q, %v", got, err)
	}
	if got, err := b.OpenSalted(b.SealSalted("a\nb")); err != nil || got != "a\nb" {
		t.Errorf("salted round trip = %q, %v", got, err)
	}
	if got, err := b.OpenGCM(b.SealGCM("secret")); err != nil || got != "secret" {
		t.Errorf("GCM round trip = %q, %v", got, err)
	}
}
