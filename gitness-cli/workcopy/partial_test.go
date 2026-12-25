package workcopy

import (
	"slices"
	"testing"

	"gitness-cli/scion"
)

func TestFolders(t *testing.T) {
	for _, c := range []struct{ in, want []string }{
		{nil, nil},
		{[]string{"web/", "./docs", "web"}, []string{"docs", "web"}},
		{[]string{"a/b", "a", "a-b", "a/b/c"}, []string{"a", "a-b"}},
		{[]string{"web", "."}, nil},
		{[]string{"../../web"}, []string{"web"}},
	} {
		if got, err := folders(c.in); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%q: got %q %v, want %q", c.in, got, err, c.want)
		}
	}
	if _, err := folders([]string{".git/hooks"}); err == nil {
		t.Error("the folder of git is accepted")
	}
}

// A partial working copy has the same files as "git sparse-checkout set web/app docs".
func TestOpened(t *testing.T) {
	c := &Copy{state: state{Folders: []string{"docs", "web/app"}}}
	for p, want := range map[string]bool{
		"README.md": true, "docs/a": true, "docs/b/c": true, "web/package.json": true, "web/app/x": true, "web/app/y/z": true,
		"web/other/x": false, "web/app2/x": false, "api/x": false, "docs2/x": false,
	} {
		if c.has(p) != want {
			t.Errorf("%s: has = %v", p, !want)
		}
	}
	if !(&Copy{}).has("api/x") {
		t.Error("a whole working copy has everything")
	}
}

// Amending keeps what the changeset does in the files which aren't there.
func TestOutside(t *testing.T) {
	c := &Copy{state: state{Folders: []string{"web"}}}
	got := c.outside([]scion.Change{{Path: "api/x"}, {Path: "readme"}, {Path: "web/a"}, {Path: "zoo/y"}})
	if len(got) != 2 || got[0].Path != "api/x" || got[1].Path != "zoo/y" {
		t.Error(got)
	}
}
