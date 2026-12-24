package gitx

import (
	"strings"
	"testing"
)

func TestRefSearch(t *testing.T) {
	names := []string{"main", "Maintenance", "feat/main", "v1.0", "v1x0"}
	for search, want := range map[string]string{
		"":       "main Maintenance feat/main v1.0 v1x0",
		"MAIN":   "main Maintenance feat/main",
		"^main":  "main Maintenance",
		"main$":  "main feat/main",
		"^main$": "main",
		"^f*n$":  "feat/main",
		"1.0":    "v1.0",
		"(":      "",
	} {
		var got []string
		for _, n := range names {
			if refSearch(search).MatchString(strings.ToLower(n)) {
				got = append(got, n)
			}
		}
		if s := strings.Join(got, " "); s != want {
			t.Errorf("%q: %q, want %q", search, s, want)
		}
	}
}
