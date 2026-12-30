package infra

import (
	"strings"
	"testing"
)

func TestOrder(t *testing.T) {
	several, one := &Provider{Name: "Several", Clouds: true}, &Provider{Name: "One"}
	for _, x := range []struct {
		p    *Provider
		o    Order
		want string
	}{
		{several, Order{"scaleway", "fr-par", "shop"}, ""},
		{several, Order{"", "fr-par", "shop"}, "cloud: one of"},
		{several, Order{"..", "fr-par", "shop"}, "cloud: one of"},
		{several, Order{"scaleway", "a/b", "shop"}, "region:"},
		{several, Order{"scaleway", "fr-par", "My_Shop"}, "bucket:"},
		{one, Order{"", "fr-par", "shop"}, ""},
		{one, Order{"scaleway", "fr-par", "shop"}, "has only one"},
	} {
		if err := x.p.Check(x.o); (err == nil) != (x.want == "") || err != nil && !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s, %v: %v", x.p.Name, x.o, err)
		}
	}
}

func TestNameFor(t *testing.T) {
	for path, want := range map[string]string{"shop": "shop", "My_Shop.v2": "my-shop-v2", "a": "gitness-a", "__": "gitness", strings.Repeat("a", 49) + ".b": strings.Repeat("a", 49)} {
		got := NameFor(path)
		if got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
		if err := Find("cwcloud").Check(Order{"scaleway", "fr-par", got}); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
}
