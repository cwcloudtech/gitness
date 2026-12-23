package httpx

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestClientIP(t *testing.T) {
	TrustedProxies = []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24")}
	defer func() { TrustedProxies = nil }()
	for _, x := range []struct{ peer, header, want string }{
		{"172.18.0.3:4000", "8.8.8.8", "8.8.8.8"},
		{"127.0.0.1:4000", "::ffff:8.8.8.8", "8.8.8.8"},
		{"198.51.100.9:4000", "2A01:0E0A::0001", "2a01:e0a::1"},
		{"9.9.9.9:4000", "8.8.8.8", "9.9.9.9"}, // not a proxy: it can't pretend to be someone else
		{"[::1]:4000", "", "::1"},
		{"10.0.0.1:4000", "1.2.3.4, 5.6.7.8", "10.0.0.1"},
		{"[fe80::1%eth0]:4000", "", "fe80::1"},
		{"@", "", ""},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = x.peer
		r.Header.Set("X-Real-Ip", x.header)
		if got := ClientIP(r); got != x.want {
			t.Errorf("%s with %q: %q, want %q", x.peer, x.header, got, x.want)
		}
	}
}
