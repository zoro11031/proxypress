// SPDX-License-Identifier: GPL-3.0-or-later

package auth

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"proxypress/internal/config"
)

func TestLazySessionSecretAndCookies(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.CacheDir = dir
	cfg.Password = "secret"

	mgr := NewManager(cfg)
	keyPath := filepath.Join(dir, "session.key")
	if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
		t.Fatal("session.key must not be created eagerly on NewManager")
	}

	tok, err := mgr.MakeSession(time.Hour)
	if err != nil {
		t.Fatalf("MakeSession: %v", err)
	}
	st, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("session.key missing after MakeSession: %v", err)
	}
	// Windows does not report Unix permission bits.
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 perms on session.key, got %v", st.Mode().Perm())
	}
	if !mgr.ValidSession(tok) {
		t.Fatal("expected token to validate")
	}

	// Changing password invalidates existing tokens even with same session.key.
	cfg2 := cfg
	cfg2.Password = "other"
	mgr2 := NewManager(cfg2)
	if mgr2.ValidSession(tok) {
		t.Fatal("token should be invalid when PASSWORD changes")
	}

	// Same password after restart still validates.
	mgr3 := NewManager(cfg)
	if !mgr3.ValidSession(tok) {
		t.Fatal("token should survive restart with same PASSWORD")
	}

	// Expired token rejected.
	now := time.Now()
	mgr.nowFn = func() time.Time { return now.Add(2 * time.Hour) }
	if mgr.ValidSession(tok) {
		t.Fatal("expired token should fail validation")
	}
}

func TestPBKDF2PasswordHash(t *testing.T) {
	if VerifyPassword("anything", DummyPasswordHash) {
		t.Fatal("dummy hash must not verify")
	}
	h, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !strings.HasPrefix(h, "pbkdf2_sha256$310000$") {
		t.Fatalf("unexpected hash prefix: %q", h)
	}
	if !VerifyPassword("correct horse battery", h) {
		t.Fatal("expected password to verify")
	}
	if VerifyPassword("wrong password", h) {
		t.Fatal("expected wrong password to fail")
	}
}

func TestBasicAuthAndFailureTracking(t *testing.T) {
	cfg := config.Default()
	cfg.CacheDir = t.TempDir()
	cfg.BasicAuth = "admin:pw123"
	mgr := NewManager(cfg)

	badReq := httptest.NewRequest("GET", "/", nil)
	badReq.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("admin:wrong")))
	for i := 0; i < 8; i++ {
		ok, rl := mgr.SignedIn(badReq, "203.0.113.10")
		if ok || rl {
			t.Fatalf("attempt %d: expected ok=false rateLimited=false, got ok=%v rl=%v", i+1, ok, rl)
		}
	}
	ok, rl := mgr.SignedIn(badReq, "203.0.113.10")
	if ok || !rl {
		t.Fatalf("expected rateLimited=true on 9th attempt, got ok=%v rl=%v", ok, rl)
	}

	goodReq := httptest.NewRequest("GET", "/", nil)
	goodReq.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("admin:pw123")))
	if ok, rl := mgr.SignedIn(goodReq, "203.0.113.20"); !ok || rl {
		t.Fatalf("expected valid basic auth from fresh IP to pass")
	}
}

func TestSameOriginHostAndETag(t *testing.T) {
	cases := []struct {
		host    string
		origin  string
		secSite string
		want    bool
	}{
		{"localhost:8642", "", "", true},
		{"localhost:8642", "http://localhost:8642", "", true},
		{"localhost:8642", "https://evil.example", "", false},
		{"localhost:8642", "http://localhost:8642", "cross-site", false},
		{"localhost:8642", "null", "", false},
		{"localhost:8642", "null", "cross-site", false},
		{"localhost:8642", "null", "same-origin", true},
	}
	for _, tc := range cases {
		r := httptest.NewRequest("POST", "http://"+tc.host+"/login", nil)
		r.Host = tc.host
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		if tc.secSite != "" {
			r.Header.Set("Sec-Fetch-Site", tc.secSite)
		}
		if got := SameOrigin(r); got != tc.want {
			t.Errorf("SameOrigin(host=%q, origin=%q, sec=%q) = %v, want %v", tc.host, tc.origin, tc.secSite, got, tc.want)
		}
	}

	if ValidHost("evil host!") != "" || ValidHost("example.com:8642") != "example.com:8642" {
		t.Fatal("ValidHost check failed")
	}
	if !ETagMatches(`W/"abc"`, `"abc"`) || !ETagMatches(`"x", "abc"`, `W/"abc"`) || !ETagMatches("*", `"abc"`) {
		t.Fatal("ETagMatches positive checks failed")
	}
	if ETagMatches(`"def"`, `"abc"`) || ETagMatches("", `"abc"`) {
		t.Fatal("ETagMatches negative checks failed")
	}
	if !ValidUsername("Alice_1.2-3") || ValidUsername("a") || ValidUsername("bad user!") {
		t.Fatal("ValidUsername check failed")
	}
	if !ValidPassword("12345678") || ValidPassword("short") {
		t.Fatal("ValidPassword check failed")
	}
}

func TestCookieValueAndHeaders(t *testing.T) {
	r := &http.Request{Header: http.Header{}}
	r.Header.Add("Cookie", "foo=1; pp_session=tok.123")
	if got := CookieValue(r, SessionCookie); got != "tok.123" {
		t.Fatalf("CookieValue = %q, want tok.123", got)
	}

	if h := AccountCookieHeader("abc", false, false); h != "pp_account=abc; Path=/; HttpOnly; SameSite=Lax" {
		t.Fatalf("unexpected session account cookie: %q", h)
	}
	if h := AccountCookieHeader("abc", true, true); !strings.Contains(h, "Max-Age=2592000") || !strings.Contains(h, "; Secure") {
		t.Fatalf("unexpected persistent secure account cookie: %q", h)
	}
	if h := AccountCookieHeader("", false, false); !strings.Contains(h, "Max-Age=0") {
		t.Fatalf("expected Max-Age=0 on logout cookie: %q", h)
	}
}
