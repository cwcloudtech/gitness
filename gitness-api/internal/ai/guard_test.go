package ai

import (
	"net/netip"
	"testing"
)

func TestAllowedAddresses(t *testing.T) {
	for address, want := range map[string][2]bool{ // with and without the private networks
		"1.1.1.1": {true, true}, "2606:4700::1111": {true, true},
		"10.0.0.1": {true, false}, "127.0.0.1": {true, false}, "::1": {true, false}, "192.168.1.1": {true, false},
		"100.64.0.1": {true, false}, "::ffff:10.0.0.1": {true, false},
		"169.254.169.254": {false, false}, "::ffff:169.254.169.254": {false, false}, "fe80::1": {false, false},
		"0.0.0.0": {false, false}, "::": {false, false}, "fd00:ec2::254": {false, false}, "100.100.100.200": {false, false},
	} {
		a := netip.MustParseAddr(address)
		if got := [2]bool{allowed(a, true), allowed(a, false)}; got != want {
			t.Errorf("%s = %v, want %v", address, got, want)
		}
	}
}
