// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"net/http"
	"testing"
	"time"
)

func TestValidatePublicURL(t *testing.T) {
	valid := []string{
		"",
		"https://proxy.example.com",
		"http://localhost:8642",
		"https://192.168.1.10:8443",
		"https://[::1]:8443",
	}
	for _, u := range valid {
		if err := ValidatePublicURL(u); err != nil {
			t.Errorf("ValidatePublicURL(%q) unexpected error: %v", u, err)
		}
	}

	invalid := []string{
		"ftp://proxy.example.com",
		"https://user:pass@proxy.example.com",
		"https://proxy.example.com/subpath",
		"https://proxy.example.com?a=1",
		"https://proxy.example.com?",
		"https://proxy.example.com#frag",
		"https://proxy.example.com#",
		"https://bad_host.example.com",
		"https://proxy.example.com:99999",
		"proxy.example.com",
	}
	for _, u := range invalid {
		if err := ValidatePublicURL(u); err == nil {
			t.Errorf("ValidatePublicURL(%q) expected error, got nil", u)
		}
	}
}

func TestProxyTrustAndClientIP(t *testing.T) {
	// Empty TRUST_PROXY ignores all proxy headers.
	none := ParseProxyTrust("")
	h := http.Header{}
	h.Set("X-Forwarded-For", "203.0.113.10")
	h.Set("CF-Connecting-IP", "1.2.3.4")
	h.Set("X-Forwarded-Proto", "https")
	if got := none.ClientIP("10.0.0.5:1234", h); got != "10.0.0.5" {
		t.Fatalf("expected peer IP 10.0.0.5, got %q", got)
	}
	if none.IsHTTPS("10.0.0.5:1234", h) {
		t.Fatal("expected IsHTTPS=false when TRUST_PROXY is empty")
	}

	// Private proxy trust uses rightmost untrusted hop in XFF and ignores spoofed CF header.
	priv := ParseProxyTrust("private")
	h2 := http.Header{}
	h2.Set("X-Forwarded-For", "198.51.100.1, 203.0.113.10, 10.0.0.5")
	h2.Set("CF-Connecting-IP", "8.8.8.8")
	h2.Set("X-Forwarded-Proto", "https")
	if got := priv.ClientIP("127.0.0.1:4444", h2); got != "203.0.113.10" {
		t.Fatalf("expected rightmost untrusted hop 203.0.113.10, got %q", got)
	}
	if !priv.IsHTTPS("127.0.0.1:4444", h2) {
		t.Fatal("expected IsHTTPS=true behind trusted proxy")
	}
	if got := priv.ClientIP("198.51.100.99:9000", h2); got != "198.51.100.99" {
		t.Fatalf("untrusted peer must not honor XFF, got %q", got)
	}

	// Cloudflare trust honors CF-Connecting-IP when behind trusted proxy.
	cf := ParseProxyTrust("cloudflare")
	if got := cf.ClientIP("172.16.0.2:8080", h2); got != "8.8.8.8" {
		t.Fatalf("expected CF-Connecting-IP 8.8.8.8, got %q", got)
	}

	// Explicit CIDR trust.
	cidr := ParseProxyTrust("192.0.2.0/24, 2001:db8::1")
	if !cidr.IsTrustedProxyIP("192.0.2.42") || !cidr.IsTrustedProxyIP("2001:db8::1") {
		t.Fatal("expected explicit CIDR/IP to be trusted")
	}
	if cidr.IsTrustedProxyIP("10.0.0.1") {
		t.Fatal("expected 10.0.0.1 not trusted in explicit CIDR mode")
	}
}

func TestLoadEnvAndArgs(t *testing.T) {
	env := map[string]string{
		"HOST":                  "0.0.0.0",
		"PORT":                  "9000",
		"NO_BROWSER":            "1",
		"PASSWORD":              "secret",
		"PUBLIC_URL":            "https://proxy.example.com/",
		"TRUST_PROXY":           "private",
		"SHARE_STORAGE_MB":      "10",
		"SHARE_DECK_MB":         "2",
		"ACCOUNT_STORAGE_MB":    "3",
		"MAX_CONNECTIONS":       "2", // clamped to 8
		"RATE_LIMIT_MAX_CONNS":  "0", // clamped to 1
		"SOCKET_TIMEOUT":        "1", // clamped to 2
		"BODY_READ_TIMEOUT":     "5",
		"RATE_LIMIT_ENABLED":    "false",
		"RATE_LIMIT_RPM":        "120",
		"RATE_LIMIT_API_RPM":    "60",
		"RATE_LIMIT_AUTH_RPM":   "10",
		"RATE_LIMIT_GLOBAL_RPM": "500",
		"DDOS_BAN_SECONDS":      "0",
		"DDOS_BAN_STRIKES":      "3",
	}
	getenv := func(k string) string { return env[k] }

	cfg, err := Load([]string{"9123"}, getenv)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Port != 9123 || cfg.Host != "0.0.0.0" || !cfg.NoBrowser {
		t.Fatalf("unexpected host/port/nobrowser: %+v", cfg)
	}
	if cfg.PublicURL != "https://proxy.example.com" {
		t.Fatalf("PublicURL trailing slash not trimmed: %q", cfg.PublicURL)
	}
	if cfg.MaxConnections != 8 || cfg.MaxConnsPerIP != 1 || cfg.SocketTimeout != 2*time.Second || cfg.BodyReadTimeout != 5*time.Second {
		t.Fatalf("unexpected clamps/timeouts: %+v", cfg)
	}
	if cfg.RateLimitEnabled {
		t.Fatal("expected RateLimitEnabled=false")
	}
	if cfg.ShareStorageBytes != 10*1048576 || cfg.ShareDeckBytes != 2*1048576 || cfg.AccountStorageBytes != 3*1048576 {
		t.Fatalf("unexpected storage quotas: %+v", cfg)
	}

	cfgFlags, err := Load([]string{"--port", "7777", "--no-browser"}, func(string) string { return "" })
	if err != nil {
		t.Fatalf("Load flags failed: %v", err)
	}
	if cfgFlags.Port != 7777 || !cfgFlags.NoBrowser {
		t.Fatalf("unexpected flag parse: %+v", cfgFlags)
	}

	if _, err := Load(nil, func(k string) string {
		if k == "BASIC_AUTH" {
			return "nocolon"
		}
		return ""
	}); err == nil {
		t.Fatal("expected BASIC_AUTH without colon to fail")
	}
}

func TestDesktopFlagsAndEnv(t *testing.T) {
	env := map[string]string{
		"HOST":               "0.0.0.0",
		"PASSWORD":           "secret",
		"BASIC_AUTH":         "nocolon",
		"RATE_LIMIT_ENABLED": "1",
	}
	getenv := func(k string) string { return env[k] }

	cfg, err := Load([]string{
		"--desktop",
		"--exit-on-stdin-eof",
		"--port", "0",
		"--app-dir", "/tmp/pp-app",
		"--assets-dir=/tmp/pp-assets",
		"--cache-dir", "/tmp/pp-cache",
	}, getenv)
	if err != nil {
		t.Fatalf("Load desktop flags failed: %v", err)
	}
	if !cfg.Desktop || !cfg.ExitOnStdinEOF {
		t.Fatalf("expected Desktop and ExitOnStdinEOF true: %+v", cfg)
	}
	if cfg.Host != DefaultHost || cfg.Port != 0 || !cfg.NoBrowser || cfg.RateLimitEnabled {
		t.Fatalf("unexpected desktop defaults: %+v", cfg)
	}
	if cfg.Password != "" || cfg.BasicAuth != "" {
		t.Fatalf("expected desktop mode to clear auth settings: %+v", cfg)
	}
	if cfg.CacheDir != "/tmp/pp-cache" {
		t.Fatalf("unexpected CacheDir: %q", cfg.CacheDir)
	}

	// Explicit --host overrides default loopback host in desktop mode.
	cfgHost, err := Load([]string{"--desktop", "--host=::1", "--port=9001"}, func(string) string { return "" })
	if err != nil {
		t.Fatalf("Load --host=::1 failed: %v", err)
	}
	if cfgHost.Host != "::1" || cfgHost.Port != 9001 {
		t.Fatalf("unexpected --host/--port= parse: %+v", cfgHost)
	}

	// DESKTOP=1 env var enables desktop mode too.
	cfgEnv, err := Load(nil, func(k string) string {
		if k == "DESKTOP" {
			return "1"
		}
		return ""
	})
	if err != nil {
		t.Fatalf("Load DESKTOP=1 failed: %v", err)
	}
	if !cfgEnv.Desktop || !cfgEnv.NoBrowser || cfgEnv.RateLimitEnabled {
		t.Fatalf("expected DESKTOP=1 to enable desktop defaults: %+v", cfgEnv)
	}
}

func TestClientIPMultipleForwardedForHeaders(t *testing.T) {
	priv := ParseProxyTrust("private")
	h := http.Header{}
	// A client-supplied header precedes the header added by the trusted proxy.
	h.Add("X-Forwarded-For", "1.2.3.4")
	h.Add("X-Forwarded-For", "203.0.113.10")
	if got := priv.ClientIP("127.0.0.1:4444", h); got != "203.0.113.10" {
		t.Fatalf("expected rightmost untrusted hop 203.0.113.10 across headers, got %q", got)
	}
}
