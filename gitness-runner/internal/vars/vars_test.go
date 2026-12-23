package vars

import (
	"slices"
	"testing"
)

func TestExpand(t *testing.T) {
	s := Set{TmpDir: "/b/p.tmp", List: []Variable{
		{Key: "A", Value: "old"}, {Key: "A", Value: "a"},
		{Key: "RAW", Value: "x$A", Raw: true},
		{Key: "B", Value: "$A-${RAW}-$NONE-$$A"},
		{Key: "CERT", Value: "content", File: true},
	}}
	for in, want := range map[string]string{
		"$A/${A}b": "a/ab", "$NONE.": ".", "$$A": "$A", "$RAW": "x$A", "$CERT": "/b/p.tmp/CERT", "50%": "50%",
	} {
		if got := s.Expand(in); got != want {
			t.Errorf("Expand(%q) = %q, want %q", in, got, want)
		}
	}
	all := s.ExpandAll()
	if got := all.Get("B"); got != "a-x$A--$A" {
		t.Errorf("B = %q", got)
	}
	if got := all.Get("RAW"); got != "x$A" {
		t.Errorf("a raw variable was expanded: %q", got)
	}
	if env := all.Env(); !slices.Contains(env, "A=a") || slices.Contains(env, "A=old") || !slices.Contains(env, "CERT=/b/p.tmp/CERT") {
		t.Errorf("env = %q", env)
	}
	if f := all.Files(); len(f) != 1 || f[0].Value != "content" {
		t.Errorf("files = %v", f)
	}
}
