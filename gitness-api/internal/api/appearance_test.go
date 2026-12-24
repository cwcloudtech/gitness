package api

import (
	"strings"
	"testing"

	"gitness-api/internal/httpx"
)

func TestCSSProblem(t *testing.T) {
	for css, want := range map[string]string{
		"":                                       "",
		":root { --accent: #123 }":               "",
		"@media (width < 9px) {\n a { b: c }\n}": "",
		`a::before { content: "}" } /* { */`:     "",
		`a::before { content: "\"}" }`:           "",
		`.a\{ { b: c }`:                          "",
		"a { b: c":                               "line 1",
		"a {}\nb {\n c {} ":                      "line 2",
		"a {}\n}":                                "a } closes nothing (line 2)",
		"/* a\nb */\na { } /* c":                 "a comment isn't closed (line 3)",
		"a { content: \"x\n }":                   "quotes isn't closed (line 1)",
	} {
		if got := cssProblem(css); want == "" && got != "" || !strings.Contains(got, want) {
			t.Errorf("%q: %q, want %q", css, got, want)
		}
	}
}

func TestPictureOf(t *testing.T) {
	for text, want := range map[string]string{
		"":                                "",
		"<svg xmlns='x'/>":                "logo.svg",
		"data:image/png;base64,iVBORw==":  "logo.png",
		"data:image/svg+xml,%3Csvg%2F%3E": "logo.svg",
		"data:image/svg+xml,hello":        "error",
		"data:text/html,<svg":             "error",
		"data:image/png;base64,%%":        "error",
		"https://example.com/a.png":       "error",
	} {
		name, content, err := pictureOf(&C{P: httpx.Params{"logo": text}}, "logo")
		if err != nil {
			name = "error"
		} else if (name == "") != (len(content) == 0) {
			t.Errorf("%q: %d bytes", text, len(content))
		}
		if name != want {
			t.Errorf("%q = %q, want %q", text, name, want)
		}
	}
}
