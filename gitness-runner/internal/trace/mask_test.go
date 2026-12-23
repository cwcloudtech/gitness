package trace

import (
	"strings"
	"testing"
)

func TestMasker(t *testing.T) {
	secrets := []string{"secret", "secret-longer", "p@ss w0rd", ""}
	for in, want := range map[string]string{
		"a secret b":             "a [MASKED] b",
		"secret-longer!":         "[MASKED]!",
		"secret-long!":           "[MASKED]-long!",
		"secresecret":            "secre[MASKED]",
		"p@ss w0rdp@ss w0rd":     "[MASKED][MASKED]",
		"sec":                    "sec",
		"token glpat-aB_1.2 end": "token glpat-[MASKED] end",
		"glpat-":                 "glpat-[MASKED]",
		"glpa glpat glpat-x\nok": "glpa glpat glpat-[MASKED]\nok",
		"é secret é":             "é [MASKED] é",
	} {
		// Each way of cutting the text in two, then byte by byte.
		for cut := 0; cut <= len(in); cut++ {
			m := NewMasker(secrets, []string{"glpat-"})
			got := string(m.Write([]byte(in[:cut]))) + string(m.Write([]byte(in[cut:]))) + string(m.Flush())
			if got != want {
				t.Fatalf("%q cut at %d: %q, want %q", in, cut, got, want)
			}
		}
		m, got := NewMasker(secrets, []string{"glpat-"}), strings.Builder{}
		for i := range len(in) {
			got.Write(m.Write([]byte{in[i]}))
		}
		got.Write(m.Flush())
		if got.String() != want {
			t.Errorf("%q byte by byte: %q, want %q", in, got.String(), want)
		}
	}
}

func TestMaskerShowsWhatIsSafe(t *testing.T) {
	m := NewMasker([]string{"secret"}, nil)
	if got := string(m.Write([]byte("hello se"))); got != "hello " {
		t.Errorf("got %q", got)
	}
	if got := string(m.Write([]byte("t"))); got != "set" {
		t.Errorf("got %q", got)
	}
}
