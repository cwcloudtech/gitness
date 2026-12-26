package api

import "testing"

func TestVariableView(t *testing.T) {
	for name, c := range map[string]struct {
		v    variable
		want any
	}{
		"shown":            {variable{Value: "a"}, "a"},
		"hidden":           {variable{Value: "a", Hidden: true}, nil},
		"a path is public": {variable{Value: "/kv/a:b", Hidden: true, Vault: true}, "/kv/a:b"},
	} {
		if got := c.v.view()["value"]; got != c.want {
			t.Errorf("%s: %v instead of %v", name, got, c.want)
		}
	}
}
