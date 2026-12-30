// SPDX-License-Identifier: GPL-3.0-or-later

package httpserver

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"proxypress/internal/config"
	"proxypress/internal/ratelimit"
)

func TestAssetManagerPageAndCSP(t *testing.T) {
	dir := t.TempDir()
	pagePath := filepath.Join(dir, "proxy-press.html")
	html := `<!doctype html><html><head><link rel="icon" href="/og.png"><title>Proxy Press</title></head><body><script>console.log("hi");</script></body></html>`
	if err := os.WriteFile(pagePath, []byte(html), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.AppDir = dir
	cfg.AssetsDir = filepath.Join(dir, "assets")
	cfg.PublicURL = "https://proxy.example.com"

	am := NewAssetManager(cfg)
	body, csp, etag, err := am.PageResponse("example.com:8642", true)
	if err != nil {
		t.Fatalf("PageResponse error: %v", err)
	}
	if etag == "" {
		t.Fatal("expected non-empty ETag")
	}
	sum := sha256.Sum256([]byte(`console.log("hi");`))
	wantHash := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	if !strings.Contains(csp, wantHash) {
		t.Fatalf("CSP missing script hash %s: %s", wantHash, csp)
	}
	if !strings.Contains(csp, "https://proxy.example.com") {
		t.Fatalf("CSP missing PUBLIC_URL: %s", csp)
	}
	if strings.Contains(csp, "cdnjs.cloudflare.com") {
		t.Fatalf("CSP should not contain cdnjs: %s", csp)
	}
	sbody := string(body)
	if !strings.Contains(sbody, `<meta name="public-url" content="https://proxy.example.com">`) {
		t.Fatalf("missing public-url meta: %s", sbody)
	}
	if !strings.Contains(sbody, `https://example.com:8642/og.png`) {
		t.Fatalf("missing og:image meta with host: %s", sbody)
	}

	// Host header cache thrashing prevented: invalid hosts collapse to single entry.
	am.ClearPageCache()
	for i := 0; i < 15; i++ {
		if _, _, _, err := am.PageResponse(fmt.Sprintf("bad host %d!", i), false); err != nil {
			t.Fatal(err)
		}
	}
	am.pageMu.Lock()
	cacheLen := len(am.pageCache)
	am.pageMu.Unlock()
	if cacheLen != 1 {
		t.Fatalf("expected invalid Host headers to collapse to 1 cache entry, got %d", cacheLen)
	}

	// LoginPage includes favicon, preview tags, graphite/cerulean theme, and inline SVG logo.
	loginHTML := string(am.LoginPage("example.com", false, `<p class="err">Bad</p>`, ""))
	if !strings.Contains(loginHTML, `<link rel="icon" href="/og.png">`) || !strings.Contains(loginHTML, `<p class="err">Bad</p>`) {
		t.Fatalf("LoginPage missing expected fragments: %s", loginHTML)
	}
	for _, want := range []string{"#1d1e20", "#232427", "#3daee9", "#74777f", "data:image/svg+xml,"} {
		if !strings.Contains(loginHTML, want) {
			t.Fatalf("LoginPage missing graphite/cerulean token or logo %q: %s", want, loginHTML)
		}
	}
	for _, legacy := range []string{"#543eaa", "#ad9ff2", "#121a24", "#18232e", "#d0c5ff"} {
		if strings.Contains(loginHTML, legacy) {
			t.Fatalf("LoginPage still contains legacy color %q: %s", legacy, loginHTML)
		}
	}
}

func TestAssetManagerManifestAndPaths(t *testing.T) {
	dir := t.TempDir()
	assets := filepath.Join(dir, "assets")
	runtimeAssets := filepath.Join(dir, "runtime-assets")
	if err := os.MkdirAll(filepath.Join(assets, "fonts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(assets, "frames", "test.mse-style"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(assets, "vendor"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(runtimeAssets, "vendor"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(assets, "fonts", "Beleren.ttf"), []byte("font"), 0o644); err != nil {
		t.Fatal(err)
	}
	stylePath := filepath.Join(assets, "frames", "test.mse-style", "style")
	if err := os.WriteFile(stylePath, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assets, "vendor", "jspdf.umd.min.js"), []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtimeAssets, "vendor", "jspdf.umd.min.js"), []byte("fresh"), 0o644); err != nil {
		t.Fatal(err)
	}

	secretFile := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(secretFile, filepath.Join(assets, "fonts", "escape.ttf"))

	cfg := config.Default()
	cfg.AppDir = dir
	cfg.AssetsDir = assets

	am := NewAssetManager(cfg)

	// Manifest invalidates when nested style file changes.
	b1, et1 := am.AssetManifestData()
	time.Sleep(20 * time.Millisecond)
	if err := os.WriteFile(stylePath, []byte("v2-edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	b2, et2 := am.AssetManifestData()
	if et1 == et2 || !strings.Contains(string(b2), "v2-edited") {
		t.Fatalf("manifest did not invalidate on nested style update: et1=%s et2=%s b1=%s b2=%s", et1, et2, b1, b2)
	}

	// Bundled jsPDF prefers runtime-assets.
	full, ctype, ok := am.AssetPath("/assets/vendor/jspdf.umd.min.js")
	if !ok || !strings.HasPrefix(ctype, "application/javascript") {
		t.Fatalf("expected bundled jsPDF asset, got ok=%v ctype=%q", ok, ctype)
	}
	raw, _ := os.ReadFile(full)
	if string(raw) != "fresh" {
		t.Fatalf("expected runtime-assets copy, got %q", raw)
	}

	// Symlink escape and traversal blocked.
	if _, _, ok := am.AssetPath("/assets/fonts/escape.ttf"); ok {
		t.Fatal("symlink escape should be rejected")
	}
	if _, _, ok := am.AssetPath("/assets/../proxy-press.html"); ok {
		t.Fatal("path traversal should be rejected")
	}
	if _, _, ok := am.AssetPath("/assets/fonts/foo%00.ttf"); ok {
		t.Fatal("null byte should be rejected")
	}

	// Style file without extension allowed.
	if _, ctype, ok := am.AssetPath("/assets/frames/test.mse-style/style"); !ok || !strings.HasPrefix(ctype, "text/plain") {
		t.Fatalf("expected style file to resolve, got ok=%v ctype=%q", ok, ctype)
	}
}

func TestServerProtocolSafeguards(t *testing.T) {
	cfg := config.Default()
	cfg.Host = "127.0.0.1"
	cfg.Port = 0
	cfg.SocketTimeout = 2 * time.Second
	cfg.BodyReadTimeout = 500 * time.Millisecond
	cfg.RateLimitEnabled = true
	cfg.MaxConnsPerIP = 8

	rl := ratelimit.NewRateLimiter(cfg)
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
			return
		}
		if r.Method == http.MethodPost {
			body, berr := readBody(w, r, cfg, config.MaxBody, "Body too large")
			if berr != nil {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(berr.Status)
				_ = json.NewEncoder(w).Encode(map[string]string{"message": berr.Message})
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	srv := NewServer(cfg, rl, mux)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	// Oversized URI -> 414.
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Get("http://" + addr + "/" + strings.Repeat("a", 4200))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusRequestURITooLong {
		t.Fatalf("expected 414, got %d", resp.StatusCode)
	}

	// Too many headers -> 431.
	req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/healthz", nil)
	for i := 0; i < 70; i++ {
		req.Header.Set(fmt.Sprintf("X-Pad-%d", i), "1")
	}
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
		t.Fatalf("expected 431, got %d", resp.StatusCode)
	}

	// Missing Content-Length on POST -> 411.
	c, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(c, "POST /upload HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n")
	rawResp, _ := io.ReadAll(c)
	_ = c.Close()
	if !strings.Contains(string(rawResp), "411") {
		t.Fatalf("expected 411 for missing Content-Length, got %q", string(rawResp))
	}

	// Slow-POST body timeout -> 408.
	c2, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(c2, "POST /upload HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 100\r\n\r\n{\"a\":")
	_ = c2.SetReadDeadline(time.Now().Add(3 * time.Second))
	slowResp, _ := io.ReadAll(c2)
	_ = c2.Close()
	if !strings.Contains(string(slowResp), "408") {
		t.Fatalf("expected 408 for Slow-POST, got %q", string(slowResp))
	}
}
