package api

import (
	"strings"
	"testing"
)

func TestTicketCommand(t *testing.T) {
	for text, want := range map[string][2]string{
		"!ai-ask who wrote this?":           {"ask", "who wrote this?"},
		"!ai-code fix it\r\n\r\nand test":   {"code", "fix it\n\nand test"},
		"Hello\n!ai-spec\nadd a page":       {"spec", "add a page"},
		"!ai-code":                          {"code", ""},
		"!ai-code   ":                       {"code", ""},
		"!ai-coder fix it":                  {},
		"please !ai-code fix it":            {},
		"> !ai-code fix it":                 {},
		"    !ai-code fix it":               {},
		"```\n!ai-code fix it\n```":         {},
		"```\n!ai-ask a\n```\n!ai-spec b":   {"spec", "b"},
		"!ai-ask first\n!ai-code second":    {"ask", "first\n!ai-code second"},
		"~~~\n```\n!ai-code fix it\n~~~\nx": {},
	} {
		if action, prompt := ticketCommand(text); action != want[0] || prompt != want[1] {
			t.Errorf("%q: %q, %q", text, action, prompt)
		}
	}
}

func TestNewCommand(t *testing.T) {
	for _, c := range []struct {
		old, text    string
		mine, called bool
	}{
		{"", "!ai-code fix it", true, true},
		{"Hello", "Hello\n!ai-code fix it", true, true},
		{"!ai-code fix it", "!ai-code fix it and test", true, true},
		{"!ai-spec fix it", "!ai-code fix it", true, true},
		{"!ai-code\nfix it", "!ai-code\nfix this", true, true},
		{"Helo\n!ai-code fix it", "Hello\n!ai-code fix it", true, false},
		{"!ai-code fix it\r\n", "!ai-code fix it", true, false},
		{"!ai-code\n- [ ] a\n- [x] b", "!ai-code\n- [x] a\n- [ ] b", true, false},
		{"!ai-code fix it", "fix it", true, false},
		{"!ai-code fix it", "```\n!ai-code fix it\n```", true, false},
		{"!ai-code fix it", "!ai-code fix this", false, true},
		{"Hello", "Hello\n!ai-code fix it", false, true},
		{"!ai-code\nfix it", "!ai-code\nfix this", false, false},
		{"!ai-ask a\n!ai-code b", "!ai-code b", false, false},
		{"```\r\n!ai-code b\r\n```", "!ai-code b", false, false},
	} {
		if action, _ := newCommand(c.old, c.text, c.mine); (action != "") != c.called {
			t.Errorf("%q to %q, mine %v: got %q", c.old, c.text, c.mine, action)
		}
	}
}

func TestWithoutCommand(t *testing.T) {
	for text, want := range map[string]string{
		"Add a page.\n\n!ai-code": "Add a page.", "!ai-code": "", "Add a page.": "Add a page.", "": "",
	} {
		if got := withoutCommand(text); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}

func TestLineOf(t *testing.T) {
	line := 12
	added := position{NewPath: "a.go", OldPath: "a.go", NewLine: &line, HeadSHA: "0123456789abcdef", BaseSHA: "fedcba9876543210"}
	removed := position{NewPath: "b.go", OldPath: "a.go", OldLine: &line, HeadSHA: "0123456789abcdef", BaseSHA: "fedcba9876543210"}
	for want, p := range map[string]*position{"a.go:12 at 01234567": &added, "a.go:12 at fedcba98, a removed line": &removed} {
		raw := p.yaml()
		if got := lineOf(&raw); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if got := lineOf(nil); got != "" {
		t.Errorf("a comment without a line is on %q", got)
	}
}

func TestSigned(t *testing.T) {
	for _, c := range [][3]string{
		{"Done.\n", "Claude Code", "Done.\n\n*Claude Code*"},
		{"Done.\n\n*Claude Code*\n", "Claude Code", "Done.\n\n*Claude Code*"},
		{"Done by *Claude Code*", "Claude Code", "Done by *Claude Code*\n\n*Claude Code*"},
		{"Done.", "my_big\n*model*", "Done.\n\n*my\\_big \\*model\\**"},
	} {
		if got := signed(c[0], c[1]); got != c[2] {
			t.Errorf("got %q, want %q", got, c[2])
		}
	}
}

func TestMergePage(t *testing.T) {
	for page, want := range map[string]string{
		"/-/merge_requests/12": "12", "/-/merge_requests/12/diffs": "12", "/-/merge_requests/new": "", "/-/merge_requests/12x": "",
		"-two/-/merge_requests/12": "", "/-/issues/12": "", "/-/tree/main/-/merge_requests/12": "",
	} {
		got := ""
		if m := mergePageRe.FindStringSubmatch(page); m != nil {
			got = m[1]
		}
		if got != want {
			t.Errorf("%s: got %q, want %q", page, got, want)
		}
	}
}

func TestDoneRule(t *testing.T) {
	thread := "abc"
	for want, c := range map[string]struct {
		kind string
		n    note
	}{
		"`POST /api/v4/projects/7/issues/3/notes` `{\"body\"}`":                                     {issueKind, note{}},
		"`POST /api/v4/projects/7/merge_requests/3/discussions/abc/notes` `{\"body\"}`":             {mrKind, note{DiscussionID: &thread}},
		"`POST /api/v4/projects/7/issues/3/discussions/abc/notes` `{\"body\", \"internal\": true}`": {issueKind, note{DiscussionID: &thread, Confidential: true}},
	} {
		if got := doneRule(&Issuable{Kind: c.kind, IID: 3, ProjectID: 7}, &c.n); !strings.Contains(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
