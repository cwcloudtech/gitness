package api

import "testing"

func TestTimeZone(t *testing.T) {
	for name := range railsZones {
		if _, err := timeZone(name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, want := range map[string]string{"": "UTC", "UTC": "UTC", "Europe/Paris": "Europe/Paris", "Paris": "Europe/Paris"} {
		if z, err := timeZone(name); err != nil || z.String() != want {
			t.Errorf("%q: %v, %v", name, z, err)
		}
	}
	if _, err := timeZone("Local"); err == nil {
		t.Error("Local is accepted")
	}
}
