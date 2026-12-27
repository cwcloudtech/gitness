package api

import "testing"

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
