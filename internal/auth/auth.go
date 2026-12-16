// SPDX-License-Identifier: GPL-3.0-or-later

// Package auth implements site password sessions, HTTP Basic Auth, PBKDF2
// password hashing, CSRF/SameOrigin checks, cookie formatting, and ETag matching.
package auth

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"proxypress/internal/config"
	"proxypress/internal/ratelimit"
)

const (
	SessionCookie     = "pp_session"
	AccountCookie     = "pp_account"
	DummyPasswordHash = "pbkdf2_sha256$310000$00000000000000000000000000000000$0000000000000000000000000000000000000000000000000000000000000000"
)

var (
	usernameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{1,31}$`)
	hostRe     = regexp.MustCompile(`^[A-Za-z0-9.-]+(:\d{1,5})?$`)
	digitsRe   = regexp.MustCompile(`^\d+$`)
)

// Manager handles site-gate authentication, lazy session secret initialization,
// and auth failure tracking.
type Manager struct {
	cacheDir  string
	password  string
	basicAuth string

	mu     sync.Mutex
	secret []byte

	Failures *ratelimit.FailureTracker
	nowFn    func() time.Time
}

// NewManager constructs an auth Manager from cfg without eagerly touching disk.
func NewManager(cfg config.Config) *Manager {
	return &Manager{
		cacheDir:  cfg.CacheDir,
		password:  cfg.Password,
		basicAuth: cfg.BasicAuth,
		Failures:  ratelimit.NewFailureTracker(900*time.Second, 8, 200, ratelimit.MaxFailureIPs),
		nowFn:     time.Now,
	}
}

// HasPassword reports whether PASSWORD gate mode is enabled.
func (m *Manager) HasPassword() bool {
	return m.password != ""
}

// HasBasicAuth reports whether BASIC_AUTH gate mode is enabled (when PASSWORD is unset).
func (m *Manager) HasBasicAuth() bool {
	return m.password == "" && m.basicAuth != ""
}

// GetSecret lazily loads or creates CACHE/session.key (0600) and derives the HMAC key.
func (m *Manager) GetSecret() ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.secret != nil {
		return m.secret, nil
	}
	keyPath := filepath.Join(m.cacheDir, "session.key")
	key, err := os.ReadFile(keyPath)
	if err != nil || len(key) != 32 {
		key = make([]byte, 32)
		if _, rerr := rand.Read(key); rerr != nil {
			return nil, rerr
		}
		if mkErr := os.MkdirAll(m.cacheDir, 0o755); mkErr == nil {
			tmpPath := fmt.Sprintf("%s.%d.%d.tmp", keyPath, os.Getpid(), time.Now().UnixNano())
			if f, oerr := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600); oerr == nil {
				_, werr := f.Write(key)
				cerr := f.Close()
				if werr == nil && cerr == nil {
					if rerr := os.Rename(tmpPath, keyPath); rerr != nil {
						_ = os.Remove(tmpPath)
					}
				} else {
					_ = os.Remove(tmpPath)
				}
			}
		}
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(m.password))
	m.secret = mac.Sum(nil)
	return m.secret, nil
}

// MakeSession creates an HMAC-signed expiration token with the given TTL.
func (m *Manager) MakeSession(ttl time.Duration) (string, error) {
	sec, err := m.GetSecret()
	if err != nil {
		return "", err
	}
	exp := strconv.FormatInt(m.nowFn().Unix()+int64(ttl.Seconds()), 10)
	mac := hmac.New(sha256.New, sec)
	mac.Write([]byte(exp))
	return exp + "." + hex.EncodeToString(mac.Sum(nil)), nil
}

// ValidSession verifies a signed pp_session token.
func (m *Manager) ValidSession(value string) bool {
	expStr, sig, ok := strings.Cut(value, ".")
	if !ok || !digitsRe.MatchString(expStr) {
		return false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || exp < m.nowFn().Unix() {
		return false
	}
	sec, err := m.GetSecret()
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, sec)
	mac.Write([]byte(expStr))
	expected := hex.EncodeToString(mac.Sum(nil))
	return subtle.ConstantTimeCompare([]byte(sig), []byte(expected)) == 1
}

// SignedIn checks whether the incoming request satisfies PASSWORD or BASIC_AUTH.
func (m *Manager) SignedIn(r *http.Request, clientIP string) (ok bool, rateLimited bool) {
	if m.password != "" {
		val := CookieValue(r, SessionCookie)
		return val != "" && m.ValidSession(val), false
	}
	if m.basicAuth != "" {
		if m.Failures.TooMany(clientIP) {
			return false, true
		}
		expected := "Basic " + base64.StdEncoding.EncodeToString([]byte(m.basicAuth))
		got := r.Header.Get("Authorization")
		if len(got) == len(expected) && subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1 {
			return true, false
		}
		if got != "" {
			m.Failures.Record(clientIP)
		}
		return false, false
	}
	return true, false
}

// HashPassword hashes password with PBKDF2-HMAC-SHA256 matching Python's format.
func HashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	dk, err := pbkdf2.Key(sha256.New, password, salt, config.AccountPBKDF2Iters, 32)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("pbkdf2_sha256$%d$%s$%s",
		config.AccountPBKDF2Iters,
		hex.EncodeToString(salt),
		hex.EncodeToString(dk),
	), nil
}

// VerifyPassword verifies password against a stored PBKDF2-HMAC-SHA256 string.
func VerifyPassword(password, stored string) bool {
	parts := strings.SplitN(stored, "$", 4)
	if len(parts) != 4 || parts[0] != "pbkdf2_sha256" {
		return false
	}
	iters, err := strconv.Atoi(parts[1])
	if err != nil || iters < 10000 || iters > 5000000 {
		return false
	}
	salt, err := hex.DecodeString(parts[2])
	if err != nil || len(salt) < 8 {
		return false
	}
	expected, err := hex.DecodeString(parts[3])
	if err != nil || len(expected) != 32 {
		return false
	}
	actual, err := pbkdf2.Key(sha256.New, password, salt, iters, 32)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

// ValidUsername validates account usernames (2-32 ASCII chars).
func ValidUsername(username string) bool {
	return usernameRe.MatchString(username)
}

// ValidPassword validates password length (8-128 Unicode characters).
func ValidPassword(password string) bool {
	n := utf8.RuneCountInString(password)
	return n >= 8 && n <= 128
}

// SameOrigin enforces CSRF protection matching proxy-press-server.py's _same_origin.
func SameOrigin(r *http.Request) bool {
	secSite := r.Header.Get("Sec-Fetch-Site")
	if secSite == "cross-site" {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if origin == "null" {
		return secSite == "same-origin"
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return u.Host == r.Host
}

// CookieValue retrieves the raw value of the named cookie from r.
func CookieValue(r *http.Request, target string) string {
	for _, hdr := range r.Header.Values("Cookie") {
		for _, part := range strings.Split(hdr, ";") {
			name, val, ok := strings.Cut(strings.TrimSpace(part), "=")
			if ok && name == target {
				return val
			}
		}
	}
	return ""
}

// SessionCookieHeader formats Set-Cookie for pp_session.
func SessionCookieHeader(token string, maxAgeSeconds int, persistent, secure bool) string {
	sec := ""
	if secure {
		sec = "; Secure"
	}
	if token == "" {
		return fmt.Sprintf("%s=; Max-Age=0; Path=/; HttpOnly; SameSite=Lax%s", SessionCookie, sec)
	}
	if persistent && maxAgeSeconds > 0 {
		return fmt.Sprintf("%s=%s; Max-Age=%d; Path=/; HttpOnly; SameSite=Lax%s", SessionCookie, token, maxAgeSeconds, sec)
	}
	return fmt.Sprintf("%s=%s; Path=/; HttpOnly; SameSite=Lax%s", SessionCookie, token, sec)
}

// AccountCookieHeader formats Set-Cookie for pp_account.
func AccountCookieHeader(token string, remember, secure bool) string {
	sec := ""
	if secure {
		sec = "; Secure"
	}
	if token == "" {
		return fmt.Sprintf("%s=; Max-Age=0; Path=/; HttpOnly; SameSite=Lax%s", AccountCookie, sec)
	}
	maxAge := ""
	if remember {
		maxAge = fmt.Sprintf("; Max-Age=%d", config.AccountRememberDays*86400)
	}
	return fmt.Sprintf("%s=%s%s; Path=/; HttpOnly; SameSite=Lax%s", AccountCookie, token, maxAge, sec)
}

// ValidHost sanitizes the Host header before using it in meta tags or cache keys.
func ValidHost(host string) string {
	if hostRe.MatchString(host) {
		return host
	}
	return ""
}

// ETagMatches checks whether If-None-Match matches etag (supporting weak W/ and *).
func ETagMatches(inm, etag string) bool {
	if inm == "" || etag == "" {
		return false
	}
	target := strings.TrimPrefix(etag, "W/")
	for _, part := range strings.Split(inm, ",") {
		cand := strings.TrimSpace(part)
		if cand == "*" {
			return true
		}
		cand = strings.TrimPrefix(cand, "W/")
		if cand == target {
			return true
		}
	}
	return false
}
