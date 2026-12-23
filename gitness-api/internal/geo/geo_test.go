package geo

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPublic(t *testing.T) {
	for ip, want := range map[string]bool{"8.8.8.8": true, "2a01:e0a::1": true, "10.1.2.3": false, "172.17.0.1": false, "192.168.1.1": false, "127.0.0.1": false,
		"100.64.1.1": false, "203.0.113.9": false, "169.254.1.1": false, "::1": false, "fd00::1": false, "fe80::1": false, "2001:db8::1": false, "": false, "x": false} {
		if got := Public(ip); got != want {
			t.Errorf("%q = %v", ip, got)
		}
	}
}

func TestLocate(t *testing.T) {
	down := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/8.8.8.8/json" && r.URL.Query().Get("token") == "abc":
			fmt.Fprint(w, `{"country":"US","city":"Mountain View","org":"AS15169 Google"}`)
		case down:
			w.WriteHeader(429)
		case r.URL.Path == "/json/8.8.8.8":
			fmt.Fprint(w, `{"status":"success","country":"United States","countryCode":"US","regionName":"Virginia","city":"Ashburn","as":"AS15169"}`)
		default:
			fmt.Fprint(w, `{"status":"fail"}`)
		}
	}))
	defer srv.Close()
	l := &Locator{Token: "abc", ipapi: srv.URL, ipinfo: srv.URL, http: srv.Client()}
	if g := l.Locate(context.Background(), "8.8.8.8"); g == nil || g.City != "Ashburn" || g.ASN != "AS15169" || g.Source != "ip-api.com" {
		t.Errorf("first provider: %+v", g)
	}
	down = true
	if g := l.Locate(context.Background(), "8.8.8.8"); g == nil || g.City != "Mountain View" || g.CountryCode != "US" || g.Source != "ipinfo.io" {
		t.Errorf("second provider: %+v", g)
	}
	if g := l.Locate(context.Background(), "192.168.1.1"); g != nil {
		t.Errorf("a private address was sent: %+v", g)
	}
}
