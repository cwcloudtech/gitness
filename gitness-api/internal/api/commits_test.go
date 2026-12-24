package api

import (
	"regexp"
	"testing"
)

func TestAuthorPattern(t *testing.T) {
	for _, x := range []struct {
		search, name string
		want         bool
	}{
		{"Hédi", "Hedi Nasr <h@example.test>", true},
		{"hedi", "HÉDI Nasr <h@example.test>", true},
		{"hedi  nasr", "Hédi Nasr <h@example.test>", true},
		{"françois", "Francois B <f@example.test>", true},
		{"a.b", "axb <x@example.test>", false},
		{"(a", "(a <x@example.test>", true},
		{"hedi", "Heidi <x@example.test>", false},
	} {
		if got := regexp.MustCompile("(?i)" + authorPattern(x.search)).MatchString(x.name); got != x.want {
			t.Errorf("%q in %q: %v", x.search, x.name, got)
		}
	}
}
