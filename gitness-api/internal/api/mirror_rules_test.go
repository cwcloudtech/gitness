package api

import (
	"slices"
	"testing"

	"gitness-api/internal/httpx"
)

func TestMirrorRule(t *testing.T) {
	const git = "https://h/a.git"
	for name, c := range map[string]struct {
		given    httpx.Params
		git      string
		branches []string
	}{
		"without $$CREDS": {httpx.Params{"git": git, "variable": "V"}, "https://$$CREDS@h/a.git", nil},
		"with $$CREDS":    {httpx.Params{"git": "https://$$CREDS@h/a.git", "variable": "V", "target_branches": []any{"main", "prod", "main"}}, "https://$$CREDS@h/a.git", []string{"main", "prod"}},
		"a password":      {httpx.Params{"git": "https://me:secret@h/a.git", "variable": "V"}, "", nil},
		"no repository":   {httpx.Params{"git": "https://h", "variable": "V", "protocol": "scion"}, "", nil},
		"no variable":     {httpx.Params{"git": git}, "", nil},
		"no branch":       {httpx.Params{"git": git, "variable": "V", "branch": ""}, "", nil},
		"a protocol":      {httpx.Params{"git": git, "variable": "V", "protocol": "ssh"}, "", nil},
	} {
		r := &mirrorRule{Enabled: true, Branch: "main"}
		if err := r.read(c.given); (err != nil) != (c.git == "") || err == nil && (r.Git != c.git || !slices.Equal(r.TargetBranches, c.branches)) {
			t.Errorf("%s: %+v %v", name, r, err)
		}
	}
}
