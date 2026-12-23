// Package geo tells where an address is: ip-api.com first, then ipinfo.io, nothing when both
// fail. Ported from cwcloud.
package geo

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// Info is what is known about an address.
type Info struct {
	Country     string `json:"country,omitempty"`
	CountryCode string `json:"country_code,omitempty"`
	Region      string `json:"region,omitempty"`
	City        string `json:"city,omitempty"`
	Timezone    string `json:"timezone,omitempty"`
	Org         string `json:"org,omitempty"`
	ISP         string `json:"isp,omitempty"`
	ASN         string `json:"asn,omitempty"`
	Source      string `json:"source"`
}

// Locator asks the providers.
type Locator struct {
	// Token is the one of ipinfo.io, which also answers without any.
	Token         string
	ipapi, ipinfo string
	http          *http.Client
}

// New prepares the requests.
func New(token string) *Locator {
	return &Locator{Token: token, ipapi: "http://ip-api.com", ipinfo: "https://ipinfo.io", http: &http.Client{Timeout: 5 * time.Second}} // the free tier of ip-api.com has no HTTPS
}

// The networks which netip doesn't tell apart: shared, documentation, benchmarks, reserved.
var reserved = func() (list []netip.Prefix) {
	for _, p := range strings.Fields("0.0.0.0/8 100.64.0.0/10 192.0.0.0/24 192.0.2.0/24 198.18.0.0/15 198.51.100.0/24 203.0.113.0/24 240.0.0.0/4 100::/64 2001:db8::/32 2001::/23 64:ff9b:1::/48") {
		list = append(list, netip.MustParsePrefix(p))
	}
	return list
}()

// Public reports an address of the Internet: the others are never sent to a provider.
func Public(ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil || !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, p := range reserved {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// Locate finds a public address, nil when it's unknown.
func (l *Locator) Locate(ctx context.Context, ip string) *Info {
	if !Public(ip) {
		return nil
	}
	var a struct {
		Status, Country, CountryCode, RegionName, City, Timezone, ISP, Org, As string
	}
	if l.get(ctx, l.ipapi+"/json/"+url.PathEscape(ip)+"?fields=status,country,countryCode,regionName,city,timezone,isp,org,as", &a) && a.Status == "success" {
		return &Info{Country: a.Country, CountryCode: a.CountryCode, Region: a.RegionName, City: a.City, Timezone: a.Timezone, Org: a.Org, ISP: a.ISP, ASN: a.As, Source: "ip-api.com"}
	}
	address := l.ipinfo + "/" + url.PathEscape(ip) + "/json"
	if l.Token != "" {
		address += "?token=" + url.QueryEscape(l.Token)
	}
	var b struct {
		Country, Region, City, Timezone, Org string
		Bogon                                bool
	}
	if !l.get(ctx, address, &b) || b.Bogon || b.Country == "" && b.City == "" {
		return nil
	}
	return &Info{Country: b.Country, CountryCode: b.Country, Region: b.Region, City: b.City, Timezone: b.Timezone, Org: b.Org, Source: "ipinfo.io"}
}

func (l *Locator) get(ctx context.Context, address string, v any) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil) // #nosec G704 -- a fixed host, and an address already parsed
	if err != nil {
		return false
	}
	req.Header.Set("Accept", "application/json")
	res, err := l.http.Do(req) // #nosec G704
	if err != nil {
		return false
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	return err == nil && res.StatusCode == http.StatusOK && json.Unmarshal(raw, v) == nil
}
