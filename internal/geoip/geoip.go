// Package geoip maps a heartbeat request to a 2-letter ISO 3166-1 alpha-2
// country code without ever storing or logging the client IP address.
//
// Resolution order:
//  1. CF-IPCountry, but only when the request reached the reverse proxy from a
//     Cloudflare edge address (otherwise any client could spoof the header).
//  2. An offline country MMDB (e.g. DB-IP Country Lite), looked up for the real
//     client IP: CF-Connecting-IP when the request came through Cloudflare,
//     otherwise the client IP the rate limiter uses.
//
// The IP is used in memory only and discarded right after the lookup.
package geoip

import (
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/oschwald/maxminddb-golang"
)

// Resolver resolves countries. A nil *Resolver always returns "".
type Resolver struct {
	db *maxminddb.Reader
	// DatabaseType and BuildEpoch describe the loaded MMDB (for startup logs).
	DatabaseType string
	BuildEpoch   uint
}

// Open loads an MMDB country database.
func Open(path string) (*Resolver, error) {
	db, err := maxminddb.Open(path)
	if err != nil {
		return nil, err
	}
	return &Resolver{db: db, DatabaseType: db.Metadata.DatabaseType, BuildEpoch: db.Metadata.BuildEpoch}, nil
}

// Close releases the database.
func (g *Resolver) Close() error {
	if g == nil || g.db == nil {
		return nil
	}
	return g.db.Close()
}

// HasDB reports whether an MMDB is loaded.
func (g *Resolver) HasDB() bool { return g != nil && g.db != nil }

// NormalizeCountry returns the upper-cased 2-letter code, or "" for anything
// that is not two ASCII letters, and for the Cloudflare placeholders XX
// (unknown) and T1 (Tor).
func NormalizeCountry(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if len(s) != 2 || s[0] < 'A' || s[0] > 'Z' || s[1] < 'A' || s[1] > 'Z' {
		return ""
	}
	if s == "XX" || s == "T1" {
		return ""
	}
	return s
}

// Country returns the country code for the request, or "" if unknown.
// peer is the address that connected to the reverse proxy (the client IP as
// seen through the trusted proxy settings).
func (g *Resolver) Country(r *http.Request, peer string) string {
	clientIP := peer
	if p, err := netip.ParseAddr(strings.TrimSpace(peer)); err == nil && isCloudflare(p.Unmap()) {
		if c := NormalizeCountry(r.Header.Get("CF-IPCountry")); c != "" {
			return c
		}
		if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
			clientIP = cf
		}
	}
	return g.LookupIP(clientIP)
}

// LookupIP returns the country code for an IP string using the MMDB, or "".
func (g *Resolver) LookupIP(s string) string {
	if !g.HasDB() {
		return ""
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil {
		// Maybe "ip:port".
		if ap, err2 := netip.ParseAddrPort(strings.TrimSpace(s)); err2 == nil {
			addr = ap.Addr()
		} else {
			return ""
		}
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || isCGNAT(addr) {
		return ""
	}
	ip := net.IP(addr.AsSlice())
	var rec struct {
		Country struct {
			ISOCode string `maxminddb:"iso_code"`
		} `maxminddb:"country"`
	}
	if err := g.db.Lookup(ip, &rec); err != nil {
		return ""
	}
	return NormalizeCountry(rec.Country.ISOCode)
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

func isCGNAT(a netip.Addr) bool { return a.Is4() && cgnat.Contains(a) }

// Cloudflare edge ranges (https://www.cloudflare.com/ips/, retrieved 2026-12).
var cloudflareRanges = func() []netip.Prefix {
	cidrs := []string{
		"173.245.48.0/20", "103.21.244.0/22", "103.22.200.0/22", "103.31.4.0/22",
		"141.101.64.0/18", "108.162.192.0/18", "190.93.240.0/20", "188.114.96.0/20",
		"197.234.240.0/22", "198.41.128.0/17", "162.158.0.0/15", "104.16.0.0/13",
		"104.24.0.0/14", "172.64.0.0/13", "131.0.72.0/22",
		"2400:cb00::/32", "2606:4700::/32", "2803:f800::/32", "2405:b500::/32",
		"2405:8100::/32", "2a06:98c0::/29", "2c0f:f248::/32",
	}
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		out = append(out, netip.MustParsePrefix(c))
	}
	return out
}()

func isCloudflare(a netip.Addr) bool {
	for _, p := range cloudflareRanges {
		if p.Contains(a) {
			return true
		}
	}
	return false
}
