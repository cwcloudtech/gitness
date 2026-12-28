package api

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestExcerpt(t *testing.T) {
	if got := excerpt("\t return total\r", "TOTAL"); got != "return total" {
		t.Errorf("a short line: %q", got)
	}
	long := strings.Repeat("é", 5000) + "needle" + strings.Repeat("è", 5000)
	got := excerpt(long, "Needle")
	if !strings.Contains(got, "needle") || len(got) > 240 || !utf8.ValidString(got) {
		t.Errorf("a long line: %d bytes, %q", len(got), got)
	}
	// The lower case of some letters is longer or shorter: it may miss the text, never fail.
	excerpt(strings.Repeat("Ⱥ", 300)+"x", "x")
}
