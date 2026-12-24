package ai

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// Transport refuses the addresses a connection must never reach. The check is made when
// connecting, so a name can't resolve to something else afterwards.
func Transport(allowPrivate bool) http.RoundTripper {
	t := http.DefaultTransport.(*http.Transport).Clone()
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return err
		}
		if !Allowed(ap.Addr(), allowPrivate) {
			return fmt.Errorf("the address %s isn't allowed", ap.Addr())
		}
		return nil
	}}
	t.DialContext = d.DialContext
	return t
}

// cloudMetadata are the metadata services outside of the link-local range.
var cloudMetadata = []netip.Addr{netip.MustParseAddr("fd00:ec2::254"), netip.MustParseAddr("100.100.100.200")}

// Allowed always refuses the link-local range, where the clouds serve their credentials. The
// private networks are allowed or not by the configuration: a gateway often lives there.
func Allowed(a netip.Addr, allowPrivate bool) bool {
	a = a.Unmap()
	if !a.IsValid() || a.IsUnspecified() || a.IsLinkLocalUnicast() || a.IsMulticast() {
		return false
	}
	for _, m := range cloudMetadata {
		if a == m {
			return false
		}
	}
	return allowPrivate || !a.IsPrivate() && !a.IsLoopback() && !sharedRange.Contains(a)
}

var sharedRange = netip.MustParsePrefix("100.64.0.0/10")
