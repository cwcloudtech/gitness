package workcopy

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The rules of a .gitignore give the same answers as git.
func TestIgnore(t *testing.T) {
	files := []string{
		"a.log", "keep.log", "sub/a.log", "sub/keep.log", "build/x", "sub/build/x", "top", "sub/top", "sub/deep/er/x.tmp",
		"doc/a.txt", "doc/b/a.txt", "a#b", "#c", "x1", "x2", "xa", "sub/only", "sub/deep/only", "logs/a/b/debug", "logs/debug", "sp ace ", "é.o", "a[b", "vendor/keep/x", "vendor/y",
	}
	rules := map[string]string{
		"":     "*.log\n!keep.log\nbuild/\n/top\n# comment\n\\#c\nx[0-9]\ndoc/*.txt\nlogs/**/debug\n**/er\n*.o  \n\nvendor/*\n!vendor/keep\nx[!0-9]\n",
		"sub/": "/only\n!a.log\n",
	}
	dir := t.TempDir()
	git := func(args ...string) error {
		c := exec.Command("git", append([]string{"-c", "core.excludesFile="}, args...)...) // #nosec G204 -- fixed arguments
		c.Dir = dir
		return c.Run()
	}
	if err := git("init", "-q"); err != nil {
		t.Skip("git is needed")
	}
	var all []rule
	for _, d := range []string{"", "sub/"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, d, ".gitignore"), []byte(rules[d]), 0o600); err != nil {
			t.Fatal(err)
		}
		all = append(all, ignore(filepath.Dir(d + "x")[:max(len(d)-1, 0)], rules[d])...)
	}
	for _, f := range files {
		got := false
		for i := range f { // a file goes with its folder
			if f[i] == '/' {
				got = got || ignored(all, f[:i], true)
			}
		}
		got = got || ignored(all, f, false)
		if want := git("check-ignore", "-q", "--no-index", f) == nil; got != want {
			t.Errorf("%q: ignored = %v, git says %v", f, got, want)
		}
	}
}
