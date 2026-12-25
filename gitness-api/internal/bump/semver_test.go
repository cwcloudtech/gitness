package bump

import "testing"

func TestTagVersion(t *testing.T) {
	for in, want := range map[string]string{
		"1.2.3":             "1.2.3",
		"v1.2.3":            "1.2.3",
		"v0.0.0":            "0.0.0",
		"v1.2.3-rc.1":       "1.2.3-rc.1",
		"1.2.3-rc.1+build5": "1.2.3-rc.1+build5",
		"vv1.2.3":           "",
		"V1.2.3":            "",
		"v1.2":              "",
		"v1":                "",
		"1.2.3.4":           "",
		"v01.2.3":           "",
		"1.2.3-01":          "",
		"1.2.3-":            "",
		"release-1.2.3":     "",
		"v1.2.3\n":          "",
		"latest":            "",
		"":                  "",
	} {
		if got, ok := TagVersion(in); ok != (want != "") || ok && got != want {
			t.Errorf("%q: %q, %v, want %q", in, got, ok, want)
		}
	}
}

func TestNewer(t *testing.T) {
	// The order of semver.org, then sizes.
	order := []string{"0.9.10", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.9", "1.0.10", "1.10.0", "2.0.0", "99999999999999999999.0.0", "100000000000000000000.0.0"}
	for i, a := range order {
		for j, b := range order {
			if Newer(a, b) != (i > j) {
				t.Errorf("Newer(%q, %q) = %v", a, b, i <= j)
			}
		}
	}
	for _, x := range [][2]string{{"1.0.0+b", "1.0.0+a"}, {"latest", "1.0.0"}, {"2.0.0", "latest"}} {
		if Newer(x[0], x[1]) {
			t.Errorf("Newer(%q, %q)", x[0], x[1])
		}
	}
}

func TestValues(t *testing.T) {
	got, err := Values([]byte("tag: \"1.0\" # c\nimage:\n  tag: ee-2.0\n---\ntag: 3\n"), []string{"tag", "image.tag", "missing", "image"})
	if want := []string{"1.0", "3", "ee-2.0"}; err != nil || len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Errorf("%q, %v", got, err)
	}
}
