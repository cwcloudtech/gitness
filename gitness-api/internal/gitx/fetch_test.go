package gitx

import (
	"context"
	"strings"
	"testing"
)

// The token reaches git through its environment, never through its arguments.
func TestRemoteToken(t *testing.T) {
	m := Remote{URL: "https://git.example.com/a.git", Token: "s3cret-token", VerifyTLS: true}
	if s := strings.Join(fetchArgs(m), " "); strings.Contains(s, "s3cret") {
		t.Error(s)
	}
	cmd := Repo{Dir: t.TempDir()}.Command(context.Background(), m.env(), "config", "--get-all", "http.extraHeader")
	out, err := cmd.Output()
	if err != nil || !strings.HasPrefix(string(out), "Authorization: Basic ") {
		t.Errorf("%q, %v", out, err)
	}
	// The settings which every command has are still there.
	for _, v := range (Remote{}).env() {
		if strings.HasPrefix(v, "GIT_CONFIG_KEY_0") || strings.HasPrefix(v, "GIT_CONFIG_KEY_1") {
			t.Error(v)
		}
	}
}
