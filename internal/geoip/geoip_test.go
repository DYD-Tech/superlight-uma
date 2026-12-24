package geoip

import (
	"net/http"
	"os"
	"testing"
)

func req(remote string, hdr map[string]string) *http.Request {
	r, _ := http.NewRequest("POST", "/v1/heartbeat", nil)
	r.RemoteAddr = remote
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	return r
}

func TestNormalizeCountry(t *testing.T) {
	cases := map[string]string{
		"us": "US", " GB ": "GB", "CN": "CN", "": "", "XX": "", "T1": "", "xx": "",
		"USA": "", "U1": "", "1A": "", "U": "", "ÜS": "",
	}
	for in, want := range cases {
		if got := NormalizeCountry(in); got != want {
			t.Errorf("NormalizeCountry(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNilResolverAndMissingDB(t *testing.T) {
	var g *Resolver
	if got := g.Country(req("8.8.8.8:1", nil), "8.8.8.8"); got != "" {
		t.Fatalf("nil resolver: %q", got)
	}
	// Cloudflare header still works without a DB, when the peer is a Cloudflare edge.
	if got := g.Country(req("127.0.0.1:1", map[string]string{"CF-IPCountry": "gb"}), "172.67.1.2"); got != "GB" {
		t.Fatalf("cf header without db: %q", got)
	}
	if _, err := Open("/nonexistent/country.mmdb"); err == nil {
		t.Fatal("expected error for missing db")
	}
}

func TestCloudflareHeaderTrust(t *testing.T) {
	var g *Resolver
	// Spoofed header from a direct (non-Cloudflare) client is ignored.
	if got := g.Country(req("127.0.0.1:1", map[string]string{"CF-IPCountry": "US"}), "203.0.113.9"); got != "" {
		t.Fatalf("spoofed cf header trusted: %q", got)
	}
	for _, h := range []string{"XX", "T1", "", "USA"} {
		if got := g.Country(req("127.0.0.1:1", map[string]string{"CF-IPCountry": h}), "104.16.0.1"); got != "" {
			t.Fatalf("placeholder %q: %q", h, got)
		}
	}
}

func TestRealMMDB(t *testing.T) {
	path := os.Getenv("GEOIP_TEST_DB")
	if path == "" {
		path = "/workspace/uma-geoip/dbip-country-lite-2026-12.mmdb"
	}
	if _, err := os.Stat(path); err != nil {
		t.Skip("no MMDB available; set GEOIP_TEST_DB")
	}
	g, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	t.Logf("db type %s epoch %d", g.DatabaseType, g.BuildEpoch)

	for ip, want := range map[string]string{
		"8.8.8.8":              "US",
		"1.1.1.1":              "AU", // APNIC address registered in AU
		"127.0.0.1":            "",
		"10.0.0.1":             "",
		"192.168.1.1":          "",
		"100.64.0.1":           "",
		"::1":                  "",
		"not-an-ip":            "",
		"2001:4860:4860::8888": "CA", // DB-IP lite places this range in CA
	} {
		if got := g.LookupIP(ip); got != want {
			t.Errorf("LookupIP(%s) = %q, want %q", ip, got, want)
		}
	}

	// Via Cloudflare, no usable CF-IPCountry: fall back to MMDB on CF-Connecting-IP.
	r := req("127.0.0.1:1", map[string]string{"CF-IPCountry": "XX", "CF-Connecting-IP": "8.8.8.8"})
	if got := g.Country(r, "104.22.1.1"); got != "US" {
		t.Errorf("cf-connecting-ip fallback: %q", got)
	}
	// Via Cloudflare with a valid header: header wins.
	r = req("127.0.0.1:1", map[string]string{"CF-IPCountry": "JP", "CF-Connecting-IP": "8.8.8.8"})
	if got := g.Country(r, "104.22.1.1"); got != "JP" {
		t.Errorf("cf header priority: %q", got)
	}
	// Direct client: MMDB on peer IP; spoofed CF-Connecting-IP ignored.
	r = req("127.0.0.1:1", map[string]string{"CF-Connecting-IP": "1.1.1.1"})
	if got := g.Country(r, "8.8.8.8"); got != "US" {
		t.Errorf("direct client: %q", got)
	}
	// Private peer: unknown.
	if got := g.Country(req("127.0.0.1:1", nil), "127.0.0.1"); got != "" {
		t.Errorf("loopback peer: %q", got)
	}
}
