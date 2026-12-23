package glob

import "testing"

func TestMatch(t *testing.T) {
	for _, c := range []struct {
		pattern, name string
		want          bool
	}{
		{"dist", "dist", true},
		{"dist", "dist/a", false},
		{"*.log", "a.log", true},
		{"*.log", "d/a.log", false},
		{"**/*.log", "a.log", true},
		{"**/*.log", "d/e/a.log", true},
		{"d/**", "d/e/f", true},
		{"d/**", "d", true},
		{"d/**/f", "d/f", true},
		{"d/**/f", "d/a/b/f", true},
		{"d/**/f", "d/a/b/g", false},
		{"*.{zip,tar.gz}", "x.tar.gz", true},
		{"{a,b{c,d}}/x", "bd/x", true},
		{"{a,b{c,d}}/x", "b/x", false},
		{"[ab]?.txt", "b1.txt", true},
		{"[ab]?.txt", "c1.txt", false},
		{"a{b", "a{b", true},
	} {
		if got := Match(c.pattern, c.name); got != c.want {
			t.Errorf("Match(%q, %q) = %v", c.pattern, c.name, got)
		}
	}
}

func TestBase(t *testing.T) {
	for in, want := range map[string]string{"a/b/*.go": "a/b", "*.go": ".", "a/b": "a/b", "a//b/": "a/b", "**/x": "."} {
		if got := Base(in); got != want {
			t.Errorf("Base(%q) = %q, want %q", in, got, want)
		}
	}
}
