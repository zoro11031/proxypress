// SPDX-License-Identifier: GPL-3.0-or-later

package httpserver

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"proxypress/internal/auth"
	"proxypress/internal/cache"
	"proxypress/internal/config"
	"proxypress/internal/ratelimit"
	"proxypress/internal/relay"
	"proxypress/internal/store"
)

var testPNG = func() []byte {
	b, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aD1sAAAAASUVORK5CYII=")
	return b
}()

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func jsonHTTPResp(status int, v any) *http.Response {
	raw, _ := json.Marshal(v)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(raw)),
	}
}

func textHTTPResp(status int, ctype string, body []byte) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{ctype}},
		Body:       io.NopCloser(bytes.NewReader(body)),
	}
}

func setupTestEnv(t *testing.T, mutateCfg func(*config.Config), opts ...relay.Options) (*Handler, *httptest.Server) {
	t.Helper()
	tmp := t.TempDir()
	assetsDir := filepath.Join(tmp, "assets")
	if err := os.MkdirAll(filepath.Join(assetsDir, "fonts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(assetsDir, "vendor"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assetsDir, "fonts", "Test.ttf"), []byte("fontbytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assetsDir, "vendor", "jspdf.umd.min.js"), []byte("/* jspdf */"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "proxy-press.html"), []byte(`<!doctype html><html><head><title>Proxy Press</title></head><body><script>window.pp=1;</script></body></html>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "og.png"), testPNG, 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.AppDir = tmp
	cfg.AssetsDir = assetsDir
	cfg.CacheDir = filepath.Join(tmp, "cache")
	cfg.RateLimitEnabled = false
	if mutateCfg != nil {
		mutateCfg(&cfg)
	}

	rl := ratelimit.NewRateLimiter(cfg)
	authMgr := auth.NewManager(cfg)
	c := cache.New(&cfg)
	st := store.New(cfg)
	t.Cleanup(func() { _ = st.Close() })

	rel := relay.New(c, opts...)
	am := NewAssetManager(cfg)
	h := NewHandler(cfg, rl, authMgr, am, st, rel)
	srv := NewServer(cfg, rl, h)
	ts := httptest.NewServer(srv.httpSrv.Handler)
	t.Cleanup(ts.Close)
	return h, ts
}

func doReq(t *testing.T, client *http.Client, method, url string, body []byte, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, raw
}

func TestRoutesSecurityAndAuth(t *testing.T) {
	var upstreamHits atomic.Int32
	_, ts := setupTestEnv(t, func(cfg *config.Config) {
		cfg.Password = "secret"
		cfg.TrustProxy = config.ProxyTrust{}
	}, relay.Options{
		ScryfallDelay: -1,
		Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			upstreamHits.Add(1)
			return jsonHTTPResp(200, map[string]any{"ok": true}), nil
		}),
	})

	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	// Public /healthz, /og.png, and bundled jsPDF
	resp, raw := doReq(t, client, "GET", ts.URL+"/healthz", nil, nil)
	if resp.StatusCode != 200 || string(raw) != "ok" || resp.Header.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("unexpected /healthz response: %d %q", resp.StatusCode, string(raw))
	}
	resp, _ = doReq(t, client, "GET", ts.URL+"/og.png", nil, nil)
	if resp.StatusCode != 200 || resp.Header.Get("Cross-Origin-Resource-Policy") != "cross-origin" {
		t.Fatalf("unexpected /og.png response: %d corp=%q", resp.StatusCode, resp.Header.Get("Cross-Origin-Resource-Policy"))
	}
	resp, _ = doReq(t, client, "GET", ts.URL+"/og.png", nil, map[string]string{"If-None-Match": resp.Header.Get("ETag")})
	if resp.StatusCode != 304 {
		t.Fatalf("expected 304 for /og.png ETag, got %d", resp.StatusCode)
	}
	resp, raw = doReq(t, client, "GET", ts.URL+"/assets/vendor/jspdf.umd.min.js", nil, nil)
	if resp.StatusCode != 200 || string(raw) != "/* jspdf */" {
		t.Fatalf("expected public bundled jsPDF, got %d %q", resp.StatusCode, string(raw))
	}

	// Private assets blocked when signed out
	resp, _ = doReq(t, client, "GET", ts.URL+"/assets/manifest.json", nil, nil)
	if resp.StatusCode != 401 {
		t.Fatalf("expected 401 for private manifest, got %d", resp.StatusCode)
	}
	resp, _ = doReq(t, client, "GET", ts.URL+"/assets/fonts/Test.ttf", nil, nil)
	if resp.StatusCode != 401 {
		t.Fatalf("expected 401 for private font, got %d", resp.StatusCode)
	}
	resp, _ = doReq(t, client, "GET", ts.URL+"/share/assets/manifest.json", nil, nil)
	if resp.StatusCode != 404 {
		t.Fatalf("expected 404 for /share/assets/manifest.json, got %d", resp.StatusCode)
	}

	// Login page on GET /
	resp, raw = doReq(t, client, "GET", ts.URL+"/", nil, nil)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Security-Policy") != LoginCSP || !strings.Contains(string(raw), `action="/login"`) {
		t.Fatalf("expected login page, got %d csp=%q", resp.StatusCode, resp.Header.Get("Content-Security-Policy"))
	}

	// Login ignores X-Forwarded-Proto when TRUST_PROXY=""
	resp, _ = doReq(t, client, "POST", ts.URL+"/login", []byte("password=secret"), map[string]string{
		"Content-Type":      "application/x-www-form-urlencoded",
		"X-Forwarded-Proto": "https",
	})
	if resp.StatusCode != 303 || strings.Contains(resp.Header.Get("Set-Cookie"), "Secure") {
		t.Fatalf("expected 303 without Secure cookie, got %d cookie=%q", resp.StatusCode, resp.Header.Get("Set-Cookie"))
	}
	cookie := strings.SplitN(resp.Header.Get("Set-Cookie"), ";", 2)[0]
	authH := map[string]string{"Cookie": cookie}

	// HEAD on upstream relays returns 405 without upstream calls
	for _, p := range []string{"/sf/cards/named?exact=Sol+Ring", "/mpc/2/sources/", "/deck?u=https://moxfield.com/decks/x", "/suggest/sol-ring"} {
		resp, _ = doReq(t, client, "HEAD", ts.URL+p, nil, authH)
		if resp.StatusCode != 405 {
			t.Fatalf("expected 405 for HEAD %s, got %d", p, resp.StatusCode)
		}
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("HEAD triggered %d upstream calls", upstreamHits.Load())
	}

	// Authenticated GET / and 304 ETag
	resp, raw = doReq(t, client, "GET", ts.URL+"/", nil, authH)
	if resp.StatusCode != 200 || !strings.Contains(string(raw), "window.pp=1;") {
		t.Fatalf("expected app HTML, got %d", resp.StatusCode)
	}
	resp, _ = doReq(t, client, "GET", ts.URL+"/", nil, map[string]string{"Cookie": cookie, "If-None-Match": resp.Header.Get("ETag")})
	if resp.StatusCode != 304 {
		t.Fatalf("expected 304 on /, got %d", resp.StatusCode)
	}

	// Logout GET->405, cross-origin POST->403, same-origin POST->303
	resp, _ = doReq(t, client, "GET", ts.URL+"/logout", nil, authH)
	if resp.StatusCode != 405 {
		t.Fatalf("expected 405 for GET /logout, got %d", resp.StatusCode)
	}
	resp, _ = doReq(t, client, "POST", ts.URL+"/logout", []byte{}, map[string]string{"Cookie": cookie, "Origin": "https://evil.example"})
	if resp.StatusCode != 403 {
		t.Fatalf("expected 403 for cross-origin /logout, got %d", resp.StatusCode)
	}
	resp, _ = doReq(t, client, "POST", ts.URL+"/logout", []byte{}, authH)
	if resp.StatusCode != 303 || !strings.Contains(resp.Header.Get("Set-Cookie"), "Max-Age=0") {
		t.Fatalf("expected 303 clearing cookie on POST /logout, got %d %q", resp.StatusCode, resp.Header.Get("Set-Cookie"))
	}
}

func TestBasicAuthRateLimitAndTrustedProxy(t *testing.T) {
	_, ts := setupTestEnv(t, func(cfg *config.Config) {
		cfg.BasicAuth = "admin:pw123"
		cfg.TrustProxy = config.ParseProxyTrust("private")
	})

	client := &http.Client{}
	badCreds := "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:wrong"))
	for i := 0; i < 8; i++ {
		resp, _ := doReq(t, client, "GET", ts.URL+"/", nil, map[string]string{
			"Authorization":   badCreds,
			"X-Forwarded-For": "198.51.100.1, 203.0.113.10, 10.0.0.5",
		})
		if resp.StatusCode != 401 {
			t.Fatalf("attempt %d expected 401, got %d", i+1, resp.StatusCode)
		}
	}
	resp, _ := doReq(t, client, "GET", ts.URL+"/", nil, map[string]string{
		"Authorization":   badCreds,
		"X-Forwarded-For": "198.51.100.99, 203.0.113.10",
	})
	if resp.StatusCode != 429 {
		t.Fatalf("expected 429 after 8 basic auth failures, got %d", resp.StatusCode)
	}

	goodCreds := "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:pw123"))
	resp, _ = doReq(t, client, "GET", ts.URL+"/", nil, map[string]string{
		"Authorization":     goodCreds,
		"X-Forwarded-Proto": "https",
	})
	if resp.StatusCode != 200 || resp.Header.Get("Cross-Origin-Opener-Policy") != "same-origin" {
		t.Fatalf("expected 200 with COOP on trusted HTTPS, got %d coop=%q", resp.StatusCode, resp.Header.Get("Cross-Origin-Opener-Policy"))
	}
}

func TestArtAndSharesRoutes(t *testing.T) {
	cardID := "11111111-1111-4111-8111-111111111111"
	nullFacesID := "22222222-2222-4222-8222-222222222222"

	_, ts := setupTestEnv(t, nil, relay.Options{
		ScryfallDelay: -1,
		Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, cardID) {
				return jsonHTTPResp(200, map[string]any{
					"id":         cardID,
					"oracle_id":  cardID,
					"name":       "Lightning Bolt",
					"layout":     "normal",
					"image_uris": map[string]any{"png": "x"},
				}), nil
			}
			if strings.HasSuffix(r.URL.Path, nullFacesID) {
				return jsonHTTPResp(200, map[string]any{
					"id":         nullFacesID,
					"oracle_id":  nullFacesID,
					"name":       "Null Faces",
					"layout":     "normal",
					"card_faces": nil,
				}), nil
			}
			return jsonHTTPResp(404, map[string]any{"object": "error"}), nil
		}),
	})

	client := &http.Client{}

	// Art upload & thumb ETag lifecycle
	resp, raw := doReq(t, client, "POST", ts.URL+"/art?card="+cardID+"&bleed=3.048", testPNG, map[string]string{"Content-Type": "image/png"})
	if resp.StatusCode != 200 {
		t.Fatalf("art upload failed: %d %s", resp.StatusCode, string(raw))
	}
	var artResp struct{ ID int64 }
	_ = json.Unmarshal(raw, &artResp)

	// Search case & accent insensitive
	resp, raw = doReq(t, client, "GET", ts.URL+"/art?q=b%C3%B3lt", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(raw), "Lightning Bolt") {
		t.Fatalf("art search failed: %d %s", resp.StatusCode, string(raw))
	}

	// Fallback thumb is no-cache and supports weak ETag 304
	resp, _ = doReq(t, client, "GET", ts.URL+"/art/1/thumb", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Cache-Control"), "no-cache") {
		t.Fatalf("expected fallback thumb no-cache, got %d %q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
	etag1 := resp.Header.Get("ETag")
	resp, _ = doReq(t, client, "GET", ts.URL+"/art/1/thumb", nil, map[string]string{"If-None-Match": "W/" + etag1})
	if resp.StatusCode != 304 {
		t.Fatalf("expected weak ETag 304, got %d", resp.StatusCode)
	}

	// Upload distinct thumb -> ETag updates & immutable
	png2 := append(append([]byte{}, testPNG...), 0)
	resp, _ = doReq(t, client, "POST", ts.URL+"/art/1/thumb", png2, map[string]string{"Content-Type": "image/png"})
	if resp.StatusCode != 200 {
		t.Fatalf("thumb upload failed: %d", resp.StatusCode)
	}
	resp, _ = doReq(t, client, "GET", ts.URL+"/art/1/thumb", nil, nil)
	if resp.StatusCode != 200 || resp.Header.Get("ETag") == etag1 || !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("expected updated immutable thumb, got etag=%s cc=%s", resp.Header.Get("ETag"), resp.Header.Get("Cache-Control"))
	}

	// Validation edge cases
	resp, _ = doReq(t, client, "POST", ts.URL+"/art?card="+nullFacesID, testPNG, map[string]string{"Content-Type": "image/png"})
	if resp.StatusCode != 400 {
		t.Fatalf("expected 400 for null card_faces, got %d", resp.StatusCode)
	}
	resp, _ = doReq(t, client, "POST", ts.URL+"/art?card="+cardID+"&bleed=nan", testPNG, map[string]string{"Content-Type": "image/png"})
	if resp.StatusCode != 400 {
		t.Fatalf("expected 400 for NaN bleed, got %d", resp.StatusCode)
	}
	bigThumb := append(append([]byte{}, testPNG...), bytes.Repeat([]byte("x"), 260*1024)...)
	resp, raw = doReq(t, client, "POST", ts.URL+"/art/1/thumb", bigThumb, map[string]string{"Content-Type": "image/png"})
	if resp.StatusCode != 413 || !strings.Contains(string(raw), "256 KB") {
		t.Fatalf("expected 413 with 256 KB message, got %d %s", resp.StatusCode, string(raw))
	}
	resp, _ = doReq(t, client, "POST", ts.URL+"/art/999999/delete", []byte("{}"), map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != 404 {
		t.Fatalf("expected 404 deleting missing art, got %d", resp.StatusCode)
	}
	resp, _ = doReq(t, client, "POST", ts.URL+"/art/1/delete", []byte("{}"), map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != 200 {
		t.Fatalf("expected 200 deleting art, got %d", resp.StatusCode)
	}
}

func TestUpstreamRelaysViaHTTP(t *testing.T) {
	_, ts := setupTestEnv(t, nil, relay.Options{
		ScryfallDelay: -1,
		Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Host {
			case "mpcfill.com":
				return jsonHTTPResp(200, map[string]any{"sources": []string{"s1"}}), nil
			case "api.scryfall.com":
				switch r.URL.Path {
				case "/cards/named":
					return jsonHTTPResp(404, map[string]any{"object": "error", "details": "Not found"}), nil
				case "/cards/collection":
					return jsonHTTPResp(200, map[string]any{
						"object":    "list",
						"not_found": []any{},
						"data":      []any{map[string]any{"id": "11111111-1111-4111-8111-111111111111", "name": "Sol Ring"}},
					}), nil
				case "/symbology":
					return jsonHTTPResp(200, map[string]any{
						"data": []any{map[string]any{"symbol": "{W}", "svg_uri": "https://svgs.scryfall.io/card-symbols/W.svg"}},
					}), nil
				}
			case "svgs.scryfall.io":
				return textHTTPResp(200, "image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)), nil
			case "api2.moxfield.com":
				return jsonHTTPResp(200, map[string]any{
					"name":       "Test Deck",
					"commanders": map[string]any{"a": map[string]any{"quantity": 1, "card": map[string]any{"name": "Sol Ring", "set": "lea", "cn": "1"}}},
				}), nil
			case "json.edhrec.com":
				return jsonHTTPResp(200, map[string]any{
					"similar": []string{"Arcane Signet"},
				}), nil
			}
			return jsonHTTPResp(404, map[string]any{}), nil
		}),
	})

	client := &http.Client{}

	// MPC GET & disallowed route
	resp, raw := doReq(t, client, "GET", ts.URL+"/mpc/2/sources/", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(raw), "s1") {
		t.Fatalf("unexpected /mpc/2/sources/: %d %s", resp.StatusCode, string(raw))
	}
	sum := sha256.Sum256(raw)
	if resp.Header.Get("ETag") != `"`+hex.EncodeToString(sum[:8])+`"` {
		t.Fatalf("unexpected MPC ETag: %q", resp.Header.Get("ETag"))
	}
	resp, _ = doReq(t, client, "GET", ts.URL+"/mpc/evil/", nil, nil)
	if resp.StatusCode != 404 {
		t.Fatalf("expected 404 for disallowed MPC path, got %d", resp.StatusCode)
	}

	// Scryfall 404 rewritten to 200 error object, and collection POST
	resp, raw = doReq(t, client, "GET", ts.URL+"/sf/cards/named?exact=Nope", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(raw), `"status":404`) {
		t.Fatalf("expected Scryfall 404 wrapped in 200, got %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doReq(t, client, "POST", ts.URL+"/sf/cards/collection", []byte(`{"identifiers":[{"name":"Sol Ring"}]}`), map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != 200 || !strings.Contains(string(raw), "Sol Ring") {
		t.Fatalf("unexpected /sf/cards/collection: %d %s", resp.StatusCode, string(raw))
	}

	// Symbology index & SVG
	resp, raw = doReq(t, client, "GET", ts.URL+"/sym/index.json", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(raw), "/sym/W.svg") {
		t.Fatalf("unexpected /sym/index.json: %d %s", resp.StatusCode, string(raw))
	}
	resp, _ = doReq(t, client, "GET", ts.URL+"/sym/W.svg", nil, nil)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/svg+xml" {
		t.Fatalf("unexpected /sym/W.svg: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	// Deck & Suggest
	resp, raw = doReq(t, client, "GET", ts.URL+"/deck?u=https://moxfield.com/decks/abc", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(raw), "1 Sol Ring (LEA) 1") {
		t.Fatalf("unexpected /deck: %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doReq(t, client, "GET", ts.URL+"/suggest/sol-ring", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(raw), "Arcane Signet") {
		t.Fatalf("unexpected /suggest/sol-ring: %d %s", resp.StatusCode, string(raw))
	}
	resp, _ = doReq(t, client, "GET", ts.URL+"/suggest/BAD_SLUG", nil, nil)
	if resp.StatusCode != 404 {
		t.Fatalf("expected 404 for bad suggest slug, got %d", resp.StatusCode)
	}
}

type failOnReadBody struct {
	readCalled bool
}

func (f *failOnReadBody) Read([]byte) (int, error) {
	f.readCalled = true
	return 0, io.EOF
}

func (f *failOnReadBody) Close() error { return nil }

func TestMPCPostSingleUpstreamCallAndAllowlist(t *testing.T) {
	var upstreamHits atomic.Int32
	var gotBody atomic.Value
	h, ts := setupTestEnv(t, nil, relay.Options{
		ScryfallDelay: -1,
		Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			upstreamHits.Add(1)
			raw, _ := io.ReadAll(r.Body)
			gotBody.Store(string(raw))
			return jsonHTTPResp(200, map[string]any{"results": []string{"ok"}}), nil
		}),
	})

	client := &http.Client{}
	wantPayload := `{"searchSettings":{},"queries":[{"query":"Sol Ring","cardType":"CARD"}]}`
	resp, raw := doReq(t, client, "POST", ts.URL+"/mpc/2/editorSearch/", []byte(wantPayload), map[string]string{
		"Content-Type": "application/json",
	})
	if resp.StatusCode != 200 || !strings.Contains(string(raw), "results") {
		t.Fatalf("unexpected POST /mpc/2/editorSearch/ response: %d %s", resp.StatusCode, string(raw))
	}
	if upstreamHits.Load() != 1 {
		t.Fatalf("expected exactly 1 upstream call for valid MPC POST, got %d", upstreamHits.Load())
	}
	if got, _ := gotBody.Load().(string); got != wantPayload {
		t.Fatalf("upstream received wrong body: got %q, want %q", got, wantPayload)
	}

	// Disallowed MPC POST must return 404 with 0 upstream calls and without reading the request body.
	unread := &failOnReadBody{}
	req := httptest.NewRequest(http.MethodPost, "/mpc/evil/", unread)
	req.Header.Set("Content-Length", "100")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for disallowed POST /mpc/evil/, got %d", rec.Code)
	}
	if unread.readCalled {
		t.Fatal("disallowed POST /mpc/evil/ should not read request body")
	}
	if upstreamHits.Load() != 1 {
		t.Fatalf("disallowed POST /mpc/evil/ must not call upstream, hits=%d", upstreamHits.Load())
	}
}

func TestDesktopModeRoutesAndChunkedPost(t *testing.T) {
	var sfBody atomic.Value
	var mpcBody atomic.Value
	_, ts := setupTestEnv(t, func(cfg *config.Config) {
		cfg.Desktop = true
		cfg.RateLimitEnabled = false
	}, relay.Options{
		ScryfallDelay: -1,
		Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			switch r.URL.Host {
			case "api.scryfall.com":
				sfBody.Store(string(raw))
				return jsonHTTPResp(200, map[string]any{
					"object":    "list",
					"not_found": []any{},
					"data":      []any{map[string]any{"id": "11111111-1111-4111-8111-111111111111", "name": "Sol Ring"}},
				}), nil
			case "mpcfill.com":
				mpcBody.Store(string(raw))
				return jsonHTTPResp(200, map[string]any{"results": []string{"mpc-ok"}}), nil
			}
			return jsonHTTPResp(404, map[string]any{}), nil
		}),
	})

	client := &http.Client{}

	// Server-only routes return 404 in desktop mode.
	serverOnly := []struct {
		method string
		path   string
	}{
		{"GET", "/shares"},
		{"POST", "/shares"},
		{"POST", "/shares/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
		{"GET", "/share/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
		{"GET", "/share/assets/vendor/jspdf.umd.min.js"},
		{"GET", "/account"},
		{"GET", "/account/me"},
		{"POST", "/account/login"},
		{"GET", "/art"},
		{"POST", "/art"},
		{"GET", "/art/1/image"},
		{"GET", "/login"},
		{"POST", "/login"},
		{"GET", "/logout"},
		{"POST", "/logout"},
	}
	for _, tc := range serverOnly {
		resp, _ := doReq(t, client, tc.method, ts.URL+tc.path, nil, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("desktop mode %s %s expected 404, got %d", tc.method, tc.path, resp.StatusCode)
		}
	}

	// Chunked POST (ContentLength = -1) works for /sf/cards/collection and /mpc/2/editorSearch/.
	chunkedReq := func(path string, payload []byte) (*http.Response, []byte) {
		pr, pw := io.Pipe()
		go func() {
			_, _ = pw.Write(payload)
			_ = pw.Close()
		}()
		req, err := http.NewRequest(http.MethodPost, ts.URL+path, pr)
		if err != nil {
			t.Fatal(err)
		}
		req.ContentLength = -1
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp, raw
	}

	resp, raw := chunkedReq("/sf/cards/collection", []byte(`{"identifiers":[{"name":"Sol Ring"}]}`))
	if resp.StatusCode != 200 || !strings.Contains(string(raw), "Sol Ring") {
		t.Fatalf("chunked POST /sf/cards/collection failed: %d %s", resp.StatusCode, string(raw))
	}
	if got, _ := sfBody.Load().(string); !strings.Contains(got, "Sol Ring") {
		t.Fatalf("upstream Scryfall did not receive chunked body: %q", got)
	}

	resp, raw = chunkedReq("/mpc/2/editorSearch/", []byte(`{"queries":[{"query":"Sol Ring"}]}`))
	if resp.StatusCode != 200 || !strings.Contains(string(raw), "mpc-ok") {
		t.Fatalf("chunked POST /mpc/2/editorSearch/ failed: %d %s", resp.StatusCode, string(raw))
	}
	if got, _ := mpcBody.Load().(string); got != `{"queries":[{"query":"Sol Ring"}]}` {
		t.Fatalf("upstream MPC did not receive chunked body: %q", got)
	}

	// Oversized chunked POST (> MaxBody) returns 413.
	oversized := bytes.Repeat([]byte("a"), config.MaxBody+100)
	resp, _ = chunkedReq("/sf/cards/collection", oversized)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized chunked /sf/cards/collection, got %d", resp.StatusCode)
	}
	resp, _ = chunkedReq("/mpc/2/editorSearch/", oversized)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized chunked /mpc/2/editorSearch/, got %d", resp.StatusCode)
	}
}

func TestPublicShareRelayRateLimitIsJSON(t *testing.T) {
	_, ts := setupTestEnv(t, func(cfg *config.Config) {
		cfg.RateLimitEnabled = true
		cfg.RateLimitRPM = 1000
		cfg.RateLimitGlobalRPM = 10000
		cfg.RateLimitAPIRPM = 1
	})
	url := ts.URL + "/share/abcdefghijklmnopqrstuvwxyzABCDEF/sf/cards/named?exact=x"
	limited := false
	for i := 0; i < 5 && !limited; i++ {
		resp, raw := doReq(t, &http.Client{}, "GET", url, nil, nil)
		if resp.StatusCode == http.StatusTooManyRequests {
			limited = true
			if !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") || !strings.Contains(string(raw), "Rate limited") {
				t.Fatalf("expected JSON 429, got type=%q body=%q", resp.Header.Get("Content-Type"), raw)
			}
		}
	}
	if !limited {
		t.Fatal("expected API tier rate limit on public share relay route")
	}
}

func TestSuggestRefusalIsJSON(t *testing.T) {
	_, ts := setupTestEnv(t, func(cfg *config.Config) { cfg.BasicAuth = "admin:pw123" })
	resp, raw := doReq(t, &http.Client{}, "GET", ts.URL+"/suggest/sol-ring", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(raw), "Signed out") ||
		!strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("expected JSON 401, got %d type=%q body=%q", resp.StatusCode, resp.Header.Get("Content-Type"), raw)
	}
}

func TestLoginAndMPCPostRequireContentLength(t *testing.T) {
	_, loginTS := setupTestEnv(t, func(cfg *config.Config) { cfg.Password = "secret" })
	_, mpcTS := setupTestEnv(t, nil)
	loginHost := strings.TrimPrefix(loginTS.URL, "http://")
	mpcHost := strings.TrimPrefix(mpcTS.URL, "http://")
	for _, tc := range []struct{ name, host, head string }{
		{"login without length", loginHost, "POST /login HTTP/1.1\r\nHost: " + loginHost + "\r\nContent-Type: application/x-www-form-urlencoded\r\n\r\n"},
		{"login chunked", loginHost, "POST /login HTTP/1.1\r\nHost: " + loginHost + "\r\nContent-Type: application/x-www-form-urlencoded\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n"},
		{"mpc without length", mpcHost, "POST /mpc/2/editorSearch/ HTTP/1.1\r\nHost: " + mpcHost + "\r\nContent-Type: application/json\r\n\r\n"},
		{"mpc chunked", mpcHost, "POST /mpc/2/editorSearch/ HTTP/1.1\r\nHost: " + mpcHost + "\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, err := net.Dial("tcp", tc.host)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			if _, err := conn.Write([]byte(tc.head)); err != nil {
				t.Fatal(err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusLengthRequired || !resp.Close {
				t.Fatalf("expected 411 with Connection: close, got %d close=%v", resp.StatusCode, resp.Close)
			}
		})
	}
}

func TestAppFilesAreGzipped(t *testing.T) {
	_, ts := setupTestEnv(t, nil)
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}

	for _, path := range []string{"/", "/assets/manifest.json", "/assets/vendor/jspdf.umd.min.js", "/assets/fonts/Test.ttf"} {
		plain, plainBody := doReq(t, client, "GET", ts.URL+path, nil, nil)
		if plain.StatusCode != 200 || plain.Header.Get("Content-Encoding") != "" || plain.Header.Get("Vary") != "Accept-Encoding" {
			t.Fatalf("%s: unexpected plain response %d %v", path, plain.StatusCode, plain.Header)
		}
		for range 2 {
			zipped, raw := doReq(t, client, "GET", ts.URL+path, nil, map[string]string{"Accept-Encoding": "br, gzip"})
			if zipped.Header.Get("Content-Encoding") != "gzip" || zipped.Header.Get("ETag") != "W/"+plain.Header.Get("ETag") {
				t.Fatalf("%s: expected a gzipped copy with a weak ETag, got %v", path, zipped.Header)
			}
			zr, err := gzip.NewReader(bytes.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}
			if body, err := io.ReadAll(zr); err != nil || !bytes.Equal(body, plainBody) {
				t.Fatalf("%s: gzipped copy differs from the plain one: %v", path, err)
			}
			again, raw := doReq(t, client, "GET", ts.URL+path, nil, map[string]string{"Accept-Encoding": "gzip", "If-None-Match": zipped.Header.Get("ETag")})
			if again.StatusCode != 304 || len(raw) != 0 || again.Header.Get("Content-Encoding") != "" {
				t.Fatalf("%s: expected an empty 304, got %d %v", path, again.StatusCode, again.Header)
			}
		}
		refused, _ := doReq(t, client, "GET", ts.URL+path, nil, map[string]string{"Accept-Encoding": "gzip;q=0"})
		if refused.Header.Get("Content-Encoding") != "" {
			t.Fatalf("%s: gzip sent although the browser refused it", path)
		}
	}

	resp, _ := doReq(t, client, "GET", ts.URL+"/og.png", nil, map[string]string{"Accept-Encoding": "gzip"})
	if resp.Header.Get("Content-Encoding") != "" {
		t.Fatal("images are already compressed and should be sent as they are")
	}
}

func TestGzippedFollowsContent(t *testing.T) {
	am := NewAssetManager(config.Default())
	for _, want := range []string{"one", "two", "two"} {
		zr, err := gzip.NewReader(bytes.NewReader(am.Gzipped("file", []byte(want))))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := io.ReadAll(zr); err != nil || string(got) != want {
			t.Fatalf("got %q, want %q (%v)", got, want, err)
		}
	}
}

func TestEnhanceRelaysToUpscaler(t *testing.T) {
	id := strings.Repeat("ab", 32)
	upscaler := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch r.Method + " " + r.URL.String() + " " + string(body) {
		case "GET /healthz ":
			_, _ = w.Write([]byte(`{"ok":true,"seconds":{"all":60.5,"text":5}}`))
		case "POST /jobs?dpi=300&mode=text art":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"id":"` + id + `"}`))
		case "GET /jobs/" + id + " ":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("jpeg"))
		default:
			t.Errorf("unexpected upscaler request %s %s %q", r.Method, r.URL, body)
		}
	}))
	t.Cleanup(upscaler.Close)
	_, on := setupTestEnv(t, func(c *config.Config) { c.UpscalerURL = upscaler.URL })
	_, off := setupTestEnv(t, nil)
	_, locked := setupTestEnv(t, func(c *config.Config) { c.UpscalerURL = upscaler.URL; c.Password = "secret" })

	foreign := map[string]string{"Origin": "https://evil.example"}
	for _, tc := range []struct {
		name, method, url, body string
		headers                 map[string]string
		status                  int
		want                    string
	}{
		{"available", "GET", on.URL + "/enhance", "", nil, 200, `{"available":true,"seconds":{"all":60.5,"text":5}}`},
		{"queue", "POST", on.URL + "/enhance?dpi=300&mode=text", "art", nil, 202, `{"id":"` + id + `"}`},
		{"result", "GET", on.URL + "/enhance/" + id, "", nil, 200, "jpeg"},
		{"bad resolution", "POST", on.URL + "/enhance?dpi=300%26x&mode=text", "art", nil, 404, ""},
		{"bad mode", "POST", on.URL + "/enhance?dpi=300&mode=x", "art", nil, 404, ""},
		{"bad job", "GET", on.URL + "/enhance/../healthz", "", nil, 404, ""},
		{"cross-origin", "POST", on.URL + "/enhance?dpi=300&mode=all", "art", foreign, 403, ""},
		{"not configured", "GET", off.URL + "/enhance", "", nil, 200, `{"available":false}`},
		{"not configured queue", "POST", off.URL + "/enhance?dpi=300&mode=all", "art", nil, 404, ""},
		{"signed out", "POST", locked.URL + "/enhance?dpi=300&mode=all", "art", nil, 401, ""},
	} {
		resp, raw := doReq(t, http.DefaultClient, tc.method, tc.url, []byte(tc.body), tc.headers)
		if resp.StatusCode != tc.status || (tc.want != "" && string(raw) != tc.want) {
			t.Errorf("%s: got %d %q, want %d %q", tc.name, resp.StatusCode, raw, tc.status, tc.want)
		}
	}
}
