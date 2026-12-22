// SPDX-License-Identifier: GPL-3.0-or-later

package main_test

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

var (
	e2eServerBin string
	e2eRepoRoot  string
	e2ePNG       []byte
)

func TestMain(m *testing.M) {
	os.Exit(runTestMain(m))
}

func runTestMain(m *testing.M) int {
	var err error
	e2ePNG, err = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aD1sAAAAASUVORK5CYII=")
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to decode test PNG: %v\n", err)
		return 1
	}

	e2eRepoRoot, err = filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to locate repo root: %v\n", err)
		return 1
	}
	if _, err := os.Stat(filepath.Join(e2eRepoRoot, "proxy-press.html")); err != nil {
		fmt.Fprintf(os.Stderr, "proxy-press.html not found at %s: %v\n", e2eRepoRoot, err)
		return 1
	}

	tmpDir, err := os.MkdirTemp("", "pp-e2e-bin-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to create temp build dir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	binName := "proxypress-server"
	goExe := "go"
	if runtime.GOOS == "windows" {
		binName += ".exe"
		goExe += ".exe"
	}
	e2eServerBin = filepath.Join(tmpDir, binName)

	goBin := filepath.Join(runtime.GOROOT(), "bin", goExe)
	if _, err := os.Stat(goBin); err != nil {
		goBin = goExe
	}

	buildCmd := exec.Command(goBin, "build", "-o", e2eServerBin, "./cmd/proxypress-server")
	buildCmd.Dir = e2eRepoRoot
	if out, err := buildCmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "failed to build proxypress-server: %v\n%s\n", err, out)
		return 1
	}

	return m.Run()
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type e2eServer struct {
	t                 *testing.T
	port              int
	env               map[string]string
	disableKeepAlives bool
	cmd               *exec.Cmd
	exited            chan error
	logs              *syncBuffer
	transport         *http.Transport
	client            *http.Client
	stopped           bool
}

type e2eResponse struct {
	Status int
	Header http.Header
	Body   []byte
	Close  bool
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func mergeEnv(base []string, overrides map[string]string) []string {
	normalize := func(k string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(k)
		}
		return k
	}
	overrideKeys := make(map[string]struct{}, len(overrides))
	for k := range overrides {
		overrideKeys[normalize(k)] = struct{}{}
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		if idx := strings.IndexByte(entry, '='); idx > 0 {
			if _, exists := overrideKeys[normalize(entry[:idx])]; exists {
				continue
			}
		}
		out = append(out, entry)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}

func startServer(t *testing.T, extraEnv map[string]string, disableKeepAlives bool) *e2eServer {
	t.Helper()
	env := map[string]string{
		"HOST":       "127.0.0.1",
		"PASSWORD":   "",
		"BASIC_AUTH": "",
		"NO_BROWSER": "1",
		"DESKTOP":    "",
	}
	for k, v := range extraEnv {
		env[k] = v
	}

	tr := &http.Transport{
		DisableKeepAlives: disableKeepAlives,
	}
	srv := &e2eServer{
		t:                 t,
		port:              freePort(t),
		env:               env,
		disableKeepAlives: disableKeepAlives,
		transport:         tr,
		client: &http.Client{
			Transport: tr,
			Timeout:   10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	srv.startProcess()
	t.Cleanup(srv.Stop)
	return srv
}

func (s *e2eServer) startProcess() {
	s.t.Helper()
	s.logs = &syncBuffer{}
	s.cmd = exec.Command(e2eServerBin, strconv.Itoa(s.port))
	s.cmd.Dir = e2eRepoRoot
	s.cmd.Env = mergeEnv(os.Environ(), s.env)
	s.cmd.Stdout = s.logs
	s.cmd.Stderr = s.logs

	if err := s.cmd.Start(); err != nil {
		s.t.Fatalf("start proxypress-server: %v", err)
	}
	s.stopped = false
	s.exited = make(chan error, 1)
	go func(cmd *exec.Cmd, ch chan error) {
		ch <- cmd.Wait()
	}(s.cmd, s.exited)

	s.waitReady()
}

func (s *e2eServer) waitReady() {
	s.t.Helper()
	probeClient := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
		},
	}
	healthURL := fmt.Sprintf("http://127.0.0.1:%d/healthz", s.port)
	for i := 0; i < 150; i++ {
		select {
		case err := <-s.exited:
			s.stopped = true
			s.t.Fatalf("server exited before becoming ready (err=%v)\nlogs:\n%s", err, s.logs.String())
		default:
		}
		resp, err := probeClient.Get(healthURL)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	s.t.Fatalf("server on port %d did not become ready\nlogs:\n%s", s.port, s.logs.String())
}

func (s *e2eServer) Stop() {
	if s.stopped || s.cmd == nil || s.cmd.Process == nil {
		return
	}
	s.stopped = true
	s.transport.CloseIdleConnections()

	if runtime.GOOS == "windows" {
		_ = s.cmd.Process.Kill()
	} else {
		_ = s.cmd.Process.Signal(syscall.SIGTERM)
	}

	select {
	case <-s.exited:
	case <-time.After(10 * time.Second):
		_ = s.cmd.Process.Kill()
		<-s.exited
	}
}

func (s *e2eServer) Restart() {
	s.t.Helper()
	s.Stop()
	s.startProcess()
}

func (s *e2eServer) do(method, path string, body any, cookie, contentType string, extra map[string]string) e2eResponse {
	s.t.Helper()
	resp, err := s.doErr(method, path, body, cookie, contentType, extra, 10*time.Second)
	if err != nil {
		s.t.Fatalf("%s %s failed: %v\nserver logs:\n%s", method, path, err, s.logs.String())
	}
	return resp
}

func (s *e2eServer) doErr(method, path string, body any, cookie, contentType string, extra map[string]string, timeout time.Duration) (e2eResponse, error) {
	var rawBody []byte
	if body != nil {
		switch v := body.(type) {
		case []byte:
			rawBody = v
		case string:
			rawBody = []byte(v)
		default:
			var err error
			rawBody, err = json.Marshal(v)
			if err != nil {
				return e2eResponse{}, fmt.Errorf("marshal body: %w", err)
			}
			if contentType == "" {
				contentType = "application/json"
			}
		}
	}

	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(rawBody)
	}
	req, err := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", s.port, path), reader)
	if err != nil {
		return e2eResponse{}, err
	}
	if body != nil {
		req.ContentLength = int64(len(rawBody))
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}

	client := s.client
	if timeout > 0 && timeout != s.client.Timeout {
		c := *s.client
		c.Timeout = timeout
		client = &c
	}

	resp, err := client.Do(req)
	if err != nil {
		return e2eResponse{}, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return e2eResponse{}, err
	}
	return e2eResponse{
		Status: resp.StatusCode,
		Header: resp.Header.Clone(),
		Body:   data,
		Close:  resp.Close,
	}, nil
}

func firstCookiePair(t *testing.T, hdr http.Header) (cookiePair, fullHeader string) {
	t.Helper()
	sc := hdr.Get("Set-Cookie")
	if sc == "" {
		t.Fatalf("expected Set-Cookie header, got none (headers: %v)", hdr)
	}
	return strings.SplitN(sc, ";", 2)[0], sc
}

func decodeJSON[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("failed to decode JSON %q: %v", string(raw), err)
	}
	return out
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func querySQLiteInt(t *testing.T, dbPath, query string, args ...any) int {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite %s: %v", dbPath, err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA busy_timeout=5000"); err != nil {
		t.Fatalf("set busy_timeout on %s: %v", dbPath, err)
	}
	var val int
	if err := db.QueryRow(query, args...).Scan(&val); err != nil {
		t.Fatalf("query %q on %s: %v", query, dbPath, err)
	}
	return val
}

func TestE2EShares(t *testing.T) {
	cacheDir := t.TempDir()
	customAssets := filepath.Join(cacheDir, "custom-assets")
	if err := os.MkdirAll(filepath.Join(customAssets, "vendor"), 0o755); err != nil {
		t.Fatalf("mkdir custom assets: %v", err)
	}
	if err := os.WriteFile(filepath.Join(customAssets, "vendor", "jspdf.umd.min.js"), []byte("/* stale mounted copy */"), 0o644); err != nil {
		t.Fatalf("write stale jspdf: %v", err)
	}

	jspdfPath := filepath.Join(e2eRepoRoot, "assets", "vendor", "jspdf.umd.min.js")
	jspdfBytes, err := os.ReadFile(jspdfPath)
	if err != nil {
		t.Fatalf("read bundled jspdf: %v", err)
	}

	const publicURL = "https://proxy.example.com"
	srv := startServer(t, map[string]string{
		"CACHE":            cacheDir,
		"PASSWORD":         "share-check",
		"BASIC_AUTH":       "",
		"NO_BROWSER":       "1",
		"PUBLIC_URL":       publicURL,
		"SHARE_STORAGE_MB": "2",
		"SHARE_DECK_MB":    "1",
		"ASSETS":           customAssets,
	}, true)

	cookie := ""
	req := func(path string, body any, auth bool, mime string, extra map[string]string) e2eResponse {
		t.Helper()
		method := http.MethodGet
		if body != nil {
			method = http.MethodPost
		}
		c := ""
		if auth {
			c = cookie
		}
		if body != nil && mime == "" {
			mime = "application/json"
		}
		return srv.do(method, path, body, c, mime, extra)
	}
	draft := func() string {
		t.Helper()
		r := req("/shares", map[string]any{}, true, "application/json", nil)
		if r.Status != http.StatusCreated {
			t.Fatalf("POST /shares status=%d body=%s", r.Status, r.Body)
		}
		return decodeJSON[struct {
			ID string `json:"id"`
		}](t, r.Body).ID
	}
	upload := func(token string, body []byte) string {
		t.Helper()
		r := req("/shares/"+token+"/images", body, true, "image/png", nil)
		if r.Status != http.StatusOK {
			t.Fatalf("image upload failed: status=%d body=%s", r.Status, r.Body)
		}
		return decodeJSON[struct {
			Hash string `json:"hash"`
		}](t, r.Body).Hash
	}
	document := func(hash string) map[string]any {
		return map[string]any{
			"app":     "proxy-press",
			"version": 1,
			"type":    "linked-deck",
			"deck": map[string]any{
				"name": "Shared <deck>",
				"entries": []map[string]any{
					{
						"uid":  "test",
						"name": "Test",
						"type": "Land",
						"qty":  100,
						"faces": []map[string]any{
							{"name": "Front", "custom": "img-front"},
						},
					},
				},
			},
			"settings": map[string]any{},
			"images":   map[string]string{"img-front": hash},
		}
	}

	// Sign in via /login
	r := req("/login", []byte("password=share-check"), false, "application/x-www-form-urlencoded", nil)
	if r.Status != http.StatusSeeOther {
		t.Fatalf("sign in: expected 303, got %d (%s)", r.Status, r.Body)
	}
	cookie, _ = firstCookiePair(t, r.Header)

	// Unauthenticated listing/creation and cross-origin creation rejected
	if st := req("/shares", nil, false, "", nil).Status; st != http.StatusUnauthorized {
		t.Fatalf("listing requires sign-in: expected 401, got %d", st)
	}
	if st := req("/shares", map[string]any{}, false, "application/json", nil).Status; st != http.StatusUnauthorized {
		t.Fatalf("creation requires sign-in: expected 401, got %d", st)
	}
	if st := req("/shares", map[string]any{}, true, "application/json", map[string]string{"Origin": "https://elsewhere.example"}).Status; st != http.StatusForbidden {
		t.Fatalf("cross-origin creation rejected: expected 403, got %d", st)
	}

	// Unique 32-char tokens and private drafts
	a, b := draft(), draft()
	if len(a) != 32 || len(b) != 32 || a == b {
		t.Fatalf("expected unique 32-char tokens, got a=%q b=%q", a, b)
	}
	if st := req("/share/"+a, nil, false, "", nil).Status; st != http.StatusNotFound {
		t.Fatalf("drafts are private: expected 404, got %d", st)
	}

	// Image upload SHA-256 and deduplication across decks
	digest := upload(a, e2ePNG)
	wantDigest := sha256Hex(e2ePNG)
	if digest != wantDigest {
		t.Fatalf("content hash mismatch: got %q want %q", digest, wantDigest)
	}
	if got := upload(b, e2ePNG); got != digest {
		t.Fatalf("images deduplicate across decks: got %q want %q", got, digest)
	}
	sharesDB := filepath.Join(cacheDir, "shares.sqlite3")
	if count := querySQLiteInt(t, sharesDB, "SELECT COUNT(*) FROM share_images"); count != 1 {
		t.Fatalf("expected 1 stored image in share_images, got %d", count)
	}

	// Publish deck a with publicUrl, reject unuploaded reference, publish deck b
	r = req("/shares/"+a, document(digest), true, "application/json", nil)
	if r.Status != http.StatusOK {
		t.Fatalf("publish deck a failed: status=%d body=%s", r.Status, r.Body)
	}
	pubResp := decodeJSON[struct {
		PublicURL string `json:"publicUrl"`
	}](t, r.Body)
	if pubResp.PublicURL != publicURL {
		t.Fatalf("publish uses public origin: got %q want %q", pubResp.PublicURL, publicURL)
	}
	if st := req("/shares/"+b, document(strings.Repeat("f", 64)), true, "application/json", nil).Status; st != http.StatusBadRequest {
		t.Fatalf("unuploaded references cannot publish: expected 400, got %d", st)
	}
	if st := req("/shares/"+b, document(digest), true, "application/json", nil).Status; st != http.StatusOK {
		t.Fatalf("publish second deck: expected 200, got %d", st)
	}

	// Restart server process -> artwork and management session survive
	srv.Restart()

	if st := req("/share/"+a+"/images/"+digest, nil, false, "", nil).Status; st != http.StatusOK {
		t.Fatalf("artwork survives server restart: expected 200, got %d", st)
	}
	if st := req("/shares", nil, true, "", nil).Status; st != http.StatusOK {
		t.Fatalf("management session survives server restart: expected 200, got %d", st)
	}

	// Public share page opens without password and includes configured CSP origin
	r = req("/share/"+a, nil, false, "", nil)
	if r.Status != http.StatusOK || !bytes.Contains(r.Body, []byte("function layout")) || !bytes.Contains(r.Body, []byte("public-url")) {
		t.Fatalf("public app opens without password: status=%d len=%d", r.Status, len(r.Body))
	}
	if csp := r.Header.Get("Content-Security-Policy"); !strings.Contains(csp, publicURL) {
		t.Fatalf("configured original origin allowed by CSP: got %q", csp)
	}

	// Bundled jsPDF survives stale mounted ASSETS directory across all asset routes
	for _, u := range []string{
		"/assets/vendor/jspdf.umd.min.js",
		"/share/assets/vendor/jspdf.umd.min.js",
		"/share/" + a + "/assets/vendor/jspdf.umd.min.js",
	} {
		r = req(u, nil, false, "", nil)
		if r.Status != http.StatusOK || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/javascript") || !bytes.Equal(r.Body, jspdfBytes) {
			t.Fatalf("bundled PDF library survives stale asset mount at %s: status=%d ctype=%q bytes=%d want=%d",
				u, r.Status, r.Header.Get("Content-Type"), len(r.Body), len(jspdfBytes))
		}
	}

	// Bundled Studio manifest and every template file survive stale mounted ASSETS directory
	r = req("/assets/studio3/manifest.json", nil, false, "", nil)
	if r.Status != http.StatusOK {
		t.Fatalf("bundled Studio manifest survives stale asset mount: status=%d", r.Status)
	}
	manifest := decodeJSON[map[string]struct {
		File  string `json:"file"`
		Bytes int    `json:"bytes"`
	}](t, r.Body)
	if len(manifest) == 0 {
		t.Fatalf("expected non-empty Studio manifest")
	}
	for name, tmpl := range manifest {
		tr := req("/assets/studio3/"+tmpl.File, nil, false, "", nil)
		if tr.Status != http.StatusOK || len(tr.Body) != tmpl.Bytes || tr.Header.Get("Content-Type") != "application/octet-stream" {
			t.Fatalf("bundled Studio template %s (%s): status=%d len=%d wantLen=%d ctype=%q",
				name, tmpl.File, tr.Status, len(tr.Body), tmpl.Bytes, tr.Header.Get("Content-Type"))
		}
	}

	// deck.json is small and reference-only; public image bytes + CORS; isolation & immutability
	r = req("/share/"+a+"/deck.json", nil, false, "", nil)
	if r.Status != http.StatusOK || len(r.Body) >= 1000 || bytes.Contains(r.Body, []byte("data:image")) {
		t.Fatalf("manifest is small and reference-only: status=%d len=%d", r.Status, len(r.Body))
	}
	r = req("/share/"+a+"/images/"+digest, nil, false, "", nil)
	if r.Status != http.StatusOK || !bytes.Equal(r.Body, e2ePNG) || r.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("public image bytes and CORS: status=%d acao=%q", r.Status, r.Header.Get("Access-Control-Allow-Origin"))
	}
	if st := req("/share/"+a+"/images/"+strings.Repeat("f", 64), nil, false, "", nil).Status; st != http.StatusNotFound {
		t.Fatalf("image must belong to this deck: expected 404, got %d", st)
	}
	if st := req("/share/"+a+"/shares", nil, false, "", nil).Status; st != http.StatusNotFound {
		t.Fatalf("token grants no management access: expected 404, got %d", st)
	}
	if st := req("/share/"+a+"/assets/manifest.json", nil, false, "", nil).Status; st != http.StatusOK {
		t.Fatalf("public viewer can load frames and fonts: expected 200, got %d", st)
	}
	if st := req("/shares/"+a+"/images", e2ePNG, true, "image/png", nil).Status; st != http.StatusConflict {
		t.Fatalf("published snapshots are immutable: expected 409, got %d", st)
	}

	// Per-deck quota (1 MB) separate from total storage quota (2 MB)
	c := draft()
	largeA := append(append([]byte{}, e2ePNG...), bytes.Repeat([]byte("a"), 600*1024)...)
	largeB := append(append([]byte{}, e2ePNG...), bytes.Repeat([]byte("b"), 600*1024)...)
	upload(c, largeA)
	r = req("/shares/"+c+"/images", largeB, true, "image/png", nil)
	if r.Status != http.StatusRequestEntityTooLarge || !bytes.Contains(r.Body, []byte("per-deck")) {
		t.Fatalf("per-deck quota is separate from total quota: status=%d body=%s", r.Status, r.Body)
	}
	if st := req("/shares/"+c+"/delete", map[string]any{}, true, "application/json", nil).Status; st != http.StatusOK {
		t.Fatalf("cancel cleans a draft: expected 200, got %d", st)
	}

	// Total storage quota (2 MB) enforced with 507
	for _, ch := range []byte{'c', 'd'} {
		tok := draft()
		payload := append(append([]byte{}, e2ePNG...), bytes.Repeat([]byte{ch}, 700*1024)...)
		upload(tok, payload)
	}
	tokOver := draft()
	overPayload := append(append([]byte{}, e2ePNG...), bytes.Repeat([]byte("e"), 700*1024)...)
	if st := req("/shares/"+tokOver+"/images", overPayload, true, "image/png", nil).Status; st != http.StatusInsufficientStorage {
		t.Fatalf("total storage quota enforced: expected 507, got %d", st)
	}

	// Revocation requires sign-in, revokes page/images, retains shared art for deck b, reclaims on last delete
	if st := req("/shares/"+a+"/delete", map[string]any{}, false, "application/json", nil).Status; st != http.StatusUnauthorized {
		t.Fatalf("revocation requires sign-in: expected 401, got %d", st)
	}
	if st := req("/shares/"+a+"/delete", map[string]any{}, true, "application/json", nil).Status; st != http.StatusOK {
		t.Fatalf("link revoked: expected 200, got %d", st)
	}
	if st := req("/share/"+a, nil, false, "", nil).Status; st != http.StatusNotFound {
		t.Fatalf("revoked page unavailable: expected 404, got %d", st)
	}
	if st := req("/share/"+a+"/images/"+digest, nil, false, "", nil).Status; st != http.StatusNotFound {
		t.Fatalf("revoked images unavailable: expected 404, got %d", st)
	}
	if st := req("/share/"+b+"/images/"+digest, nil, false, "", nil).Status; st != http.StatusOK {
		t.Fatalf("other shared deck retains deduplicated art: expected 200, got %d", st)
	}
	if st := req("/shares/"+b+"/delete", map[string]any{}, true, "application/json", nil).Status; st != http.StatusOK {
		t.Fatalf("last image reference removed: expected 200, got %d", st)
	}
	if count := querySQLiteInt(t, sharesDB, "SELECT COUNT(*) FROM share_images WHERE hash=?", digest); count != 0 {
		t.Fatalf("unreferenced artwork reclaimed: expected 0 rows for digest, got %d", count)
	}
}

func TestE2EAccounts(t *testing.T) {
	cacheDir := t.TempDir()
	baseEnv := map[string]string{
		"CACHE":              cacheDir,
		"PASSWORD":           "",
		"BASIC_AUTH":         "",
		"NO_BROWSER":         "1",
		"ACCOUNT_STORAGE_MB": "1",
	}
	srv := startServer(t, baseEnv, true)

	// 1. Unauthenticated /account/me returns 200 (never 401); /account/state returns 401
	r := srv.do(http.MethodGet, "/account/me", nil, "", "", nil)
	me := decodeJSON[struct {
		AccountsEnabled bool `json:"accountsEnabled"`
		Authenticated   bool `json:"authenticated"`
		HasData         bool `json:"hasData"`
		DeckCount       int  `json:"deckCount"`
		Revision        int  `json:"revision"`
	}](t, r.Body)
	if r.Status != http.StatusOK || !me.AccountsEnabled || me.Authenticated {
		t.Fatalf("GET /account/me unauthenticated: status=%d body=%s", r.Status, r.Body)
	}
	if st := srv.do(http.MethodGet, "/account/state", nil, "", "", nil).Status; st != http.StatusUnauthorized {
		t.Fatalf("GET /account/state requires account session: expected 401, got %d", st)
	}

	// 2. Validation and CSRF checks
	if st := srv.do(http.MethodPost, "/account/register", map[string]any{"username": "a", "password": "password123"}, "", "", nil).Status; st != http.StatusBadRequest {
		t.Fatalf("rejects 1-char username: expected 400, got %d", st)
	}
	if st := srv.do(http.MethodPost, "/account/register", map[string]any{"username": "bad user!", "password": "password123"}, "", "", nil).Status; st != http.StatusBadRequest {
		t.Fatalf("rejects invalid username chars: expected 400, got %d", st)
	}
	if st := srv.do(http.MethodPost, "/account/register", map[string]any{"username": "alice", "password": "short"}, "", "", nil).Status; st != http.StatusBadRequest {
		t.Fatalf("rejects short password: expected 400, got %d", st)
	}
	if st := srv.do(http.MethodPost, "/account/register", map[string]any{"username": "alice", "password": "password123"}, "", "", map[string]string{"Origin": "https://evil.example"}).Status; st != http.StatusForbidden {
		t.Fatalf("cross-origin register rejected: expected 403, got %d", st)
	}

	// 3. Register with remember=false -> session cookie (HttpOnly, no Max-Age)
	r = srv.do(http.MethodPost, "/account/register", map[string]any{"username": "Alice", "password": "password123", "remember": false}, "", "", nil)
	type authResp struct {
		Authenticated bool `json:"authenticated"`
		Remember      bool `json:"remember"`
		User          struct {
			Username string `json:"username"`
		} `json:"user"`
	}
	regData := decodeJSON[authResp](t, r.Body)
	aliceSessionCookie, sc := firstCookiePair(t, r.Header)
	if r.Status != http.StatusCreated || !regData.Authenticated || regData.User.Username != "Alice" || regData.Remember {
		t.Fatalf("register with remember=false: status=%d body=%s", r.Status, r.Body)
	}
	if !strings.Contains(sc, "pp_account=") || !strings.Contains(sc, "HttpOnly") || strings.Contains(sc, "Max-Age=") {
		t.Fatalf("remember=false cookie attributes unexpected: %q", sc)
	}

	// Duplicate username (case-insensitive)
	if st := srv.do(http.MethodPost, "/account/register", map[string]any{"username": "alice", "password": "password123"}, "", "", nil).Status; st != http.StatusConflict {
		t.Fatalf("duplicate username case-insensitive rejected: expected 409, got %d", st)
	}

	// 4. Login with remember=true -> persistent cookie (Max-Age=2592000)
	r = srv.do(http.MethodPost, "/account/login", map[string]any{"username": "alice", "password": "password123", "remember": true}, "", "", nil)
	loginData := decodeJSON[authResp](t, r.Body)
	aliceRememberCookie, sc := firstCookiePair(t, r.Header)
	if r.Status != http.StatusOK || !loginData.Authenticated || loginData.User.Username != "Alice" || !loginData.Remember {
		t.Fatalf("case-insensitive login with remember=true: status=%d body=%s", r.Status, r.Body)
	}
	if !strings.Contains(sc, "Max-Age=2592000") || !strings.Contains(sc, "HttpOnly") {
		t.Fatalf("remember=true sets 30-day Max-Age cookie: got %q", sc)
	}

	// 5. Wrong password returns 401
	if st := srv.do(http.MethodPost, "/account/login", map[string]any{"username": "Alice", "password": "wrongpassword"}, "", "", nil).Status; st != http.StatusUnauthorized {
		t.Fatalf("wrong password rejected: expected 401, got %d", st)
	}

	// 6. Upload custom artwork and check deduplication
	r = srv.do(http.MethodPost, "/account/images", e2ePNG, aliceRememberCookie, "image/png", nil)
	h1 := decodeJSON[struct {
		Hash string `json:"hash"`
	}](t, r.Body).Hash
	if r.Status != http.StatusOK || h1 != sha256Hex(e2ePNG) {
		t.Fatalf("account image upload returns sha256: status=%d hash=%q", r.Status, h1)
	}
	missingHash := strings.Repeat("f", 64)
	r = srv.do(http.MethodPost, "/account/images/check", map[string]any{"hashes": []string{h1, missingHash}}, aliceRememberCookie, "", nil)
	chk := decodeJSON[struct {
		Present []string `json:"present"`
		Missing []string `json:"missing"`
	}](t, r.Body)
	if r.Status != http.StatusOK || len(chk.Present) != 1 || chk.Present[0] != h1 || len(chk.Missing) != 1 || chk.Missing[0] != missingHash {
		t.Fatalf("image check reports present and missing: status=%d body=%s", r.Status, r.Body)
	}
	r = srv.do(http.MethodGet, "/account/images/"+h1, nil, aliceRememberCookie, "", nil)
	if r.Status != http.StatusOK || !bytes.Equal(r.Body, e2ePNG) || !strings.Contains(r.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("account image served to owner: status=%d cc=%q", r.Status, r.Header.Get("Cache-Control"))
	}

	// 7. Save decks + printing/alignment settings state
	stateV1 := map[string]any{
		"version": 1,
		"decks": []map[string]any{
			{
				"id":   "d1",
				"name": "Legacy Cube",
				"entries": []map[string]any{
					{
						"uid":  "e1",
						"name": "Sol Ring",
						"qty":  1,
						"faces": []map[string]any{
							{"name": "Sol Ring", "custom": "img-1"},
						},
					},
				},
			},
		},
		"settings": map[string]any{
			"pageSize":    "a4",
			"offsetX":     0.75,
			"offsetY":     -0.5,
			"backOffsetX": 1.25,
			"backOffsetY": -0.8,
			"backScaleX":  100.2,
			"backRotate":  0.15,
		},
		"calibrationProfiles": []map[string]any{
			{
				"id":       "cp1",
				"name":     "Canon Laser A4",
				"printer":  "laser",
				"settings": map[string]any{"offsetX": 0.75, "backOffsetX": 1.25},
			},
		},
		"presets": []map[string]any{
			{"id": "p1", "name": "My Preset", "settings": map[string]any{"pageSize": "a4"}},
		},
		"images": map[string]string{"img-1": h1},
	}
	r = srv.do(http.MethodPost, "/account/state", map[string]any{"state": stateV1, "baseRevision": 0}, aliceRememberCookie, "", nil)
	saved := decodeJSON[struct {
		Revision  int `json:"revision"`
		DeckCount int `json:"deckCount"`
	}](t, r.Body)
	if r.Status != http.StatusOK || saved.Revision != 1 || saved.DeckCount != 1 {
		t.Fatalf("save account state revision 1: status=%d body=%s", r.Status, r.Body)
	}

	// Unuploaded image hash in state rejected
	badState := make(map[string]any, len(stateV1))
	for k, v := range stateV1 {
		badState[k] = v
	}
	badState["images"] = map[string]string{"img-1": strings.Repeat("e", 64)}
	if st := srv.do(http.MethodPost, "/account/state", map[string]any{"state": badState, "baseRevision": 1}, aliceRememberCookie, "", nil).Status; st != http.StatusBadRequest {
		t.Fatalf("unuploaded image hash in state rejected: expected 400, got %d", st)
	}

	// Stale baseRevision triggers 409 conflict; force=true resolves conflict to rev 2
	if st := srv.do(http.MethodPost, "/account/state", map[string]any{"state": stateV1, "baseRevision": 0}, aliceRememberCookie, "", nil).Status; st != http.StatusConflict {
		t.Fatalf("stale baseRevision returns 409 conflict: expected 409, got %d", st)
	}
	r = srv.do(http.MethodPost, "/account/state", map[string]any{"state": stateV1, "baseRevision": 0, "force": true}, aliceRememberCookie, "", nil)
	saved = decodeJSON[struct {
		Revision  int `json:"revision"`
		DeckCount int `json:"deckCount"`
	}](t, r.Body)
	if r.Status != http.StatusOK || saved.Revision != 2 {
		t.Fatalf("force=true resolves conflict: status=%d body=%s", r.Status, r.Body)
	}

	// 8. Second user isolation, cross-user check oracle blocked, oversized password, re-login revocation, quota
	r = srv.do(http.MethodPost, "/account/register", map[string]any{"username": "bob", "password": "bobpassword1", "remember": false}, "", "", nil)
	if r.Status != http.StatusCreated {
		t.Fatalf("register second user bob: status=%d body=%s", r.Status, r.Body)
	}
	bobCookie, _ := firstCookiePair(t, r.Header)

	if st := srv.do(http.MethodGet, "/account/images/"+h1, nil, bobCookie, "", nil).Status; st != http.StatusNotFound {
		t.Fatalf("bob cannot read alice's unlinked image: expected 404, got %d", st)
	}
	r = srv.do(http.MethodPost, "/account/images/check", map[string]any{"hashes": []string{h1}}, bobCookie, "", nil)
	bobChk := decodeJSON[struct {
		Present []string `json:"present"`
		Missing []string `json:"missing"`
	}](t, r.Body)
	if r.Status != http.StatusOK || len(bobChk.Present) != 0 || len(bobChk.Missing) != 1 || bobChk.Missing[0] != h1 {
		t.Fatalf("images/check does not leak or link another user's hash: status=%d body=%s", r.Status, r.Body)
	}
	if st := srv.do(http.MethodGet, "/account/images/"+h1, nil, bobCookie, "", nil).Status; st != http.StatusNotFound {
		t.Fatalf("bob still cannot read alice's image after probing hash: expected 404, got %d", st)
	}
	r = srv.do(http.MethodGet, "/account/state", nil, bobCookie, "", nil)
	bobState := decodeJSON[struct {
		State json.RawMessage `json:"state"`
	}](t, r.Body)
	if r.Status != http.StatusOK || string(bytes.TrimSpace(bobState.State)) != "null" {
		t.Fatalf("bob sees empty state isolated from alice: status=%d body=%s", r.Status, r.Body)
	}

	// Oversized password (500 chars) rejected immediately
	longPw := strings.Repeat("x", 500)
	if st := srv.do(http.MethodPost, "/account/login", map[string]any{"username": "Alice", "password": longPw}, "", "", nil).Status; st != http.StatusUnauthorized {
		t.Fatalf("oversized login password rejected: expected 401, got %d", st)
	}
	if st := srv.do(http.MethodPost, "/account/password", map[string]any{"currentPassword": longPw, "newPassword": "newpassword123"}, aliceRememberCookie, "", nil).Status; st != http.StatusUnauthorized {
		t.Fatalf("oversized currentPassword rejected: expected 401, got %d", st)
	}

	// Switching users while sending old cookie revokes previous session
	r = srv.do(http.MethodPost, "/account/login", map[string]any{"username": "bob", "password": "bobpassword1", "remember": false}, aliceSessionCookie, "", nil)
	if r.Status != http.StatusOK {
		t.Fatalf("re-login with previous session cookie: status=%d body=%s", r.Status, r.Body)
	}
	bobCookie, _ = firstCookiePair(t, r.Header)
	revokedMe := decodeJSON[struct {
		Authenticated bool `json:"authenticated"`
	}](t, srv.do(http.MethodGet, "/account/me", nil, aliceSessionCookie, "", nil).Body)
	if revokedMe.Authenticated {
		t.Fatalf("previous session cookie must be revoked on re-login")
	}

	// Re-create second Alice session to verify password change revokes other sessions
	r = srv.do(http.MethodPost, "/account/login", map[string]any{"username": "Alice", "password": "password123", "remember": false}, "", "", nil)
	if r.Status != http.StatusOK {
		t.Fatalf("create second alice session: status=%d body=%s", r.Status, r.Body)
	}
	aliceSessionCookie, _ = firstCookiePair(t, r.Header)

	// Quota test for bob (1 MB limit)
	big1 := append(append([]byte{}, e2ePNG...), bytes.Repeat([]byte("a"), 600*1024)...)
	big2 := append(append([]byte{}, e2ePNG...), bytes.Repeat([]byte("b"), 600*1024)...)
	if st := srv.do(http.MethodPost, "/account/images", big1, bobCookie, "image/png", nil).Status; st != http.StatusOK {
		t.Fatalf("first 600KB upload fits 1MB quota: expected 200, got %d", st)
	}
	if st := srv.do(http.MethodPost, "/account/images", big2, bobCookie, "image/png", nil).Status; st != http.StatusInsufficientStorage {
		t.Fatalf("second 600KB upload exceeds 1MB quota: expected 507, got %d", st)
	}

	// 9. Restart server -> remembered session, state, and artwork survive
	srv.Restart()

	r = srv.do(http.MethodGet, "/account/me", nil, aliceRememberCookie, "", nil)
	me = decodeJSON[struct {
		AccountsEnabled bool `json:"accountsEnabled"`
		Authenticated   bool `json:"authenticated"`
		HasData         bool `json:"hasData"`
		DeckCount       int  `json:"deckCount"`
		Revision        int  `json:"revision"`
	}](t, r.Body)
	if r.Status != http.StatusOK || !me.Authenticated || !me.HasData || me.DeckCount != 1 || me.Revision != 2 {
		t.Fatalf("remembered session survives server restart: status=%d body=%s", r.Status, r.Body)
	}
	r = srv.do(http.MethodGet, "/account/state", nil, aliceRememberCookie, "", nil)
	gotState := decodeJSON[struct {
		State struct {
			Decks []struct {
				Name string `json:"name"`
			} `json:"decks"`
			Settings struct {
				BackOffsetX float64 `json:"backOffsetX"`
			} `json:"settings"`
			CalibrationProfiles []struct {
				Name string `json:"name"`
			} `json:"calibrationProfiles"`
		} `json:"state"`
	}](t, r.Body)
	if r.Status != http.StatusOK ||
		len(gotState.State.Decks) == 0 || gotState.State.Decks[0].Name != "Legacy Cube" ||
		gotState.State.Settings.BackOffsetX != 1.25 ||
		len(gotState.State.CalibrationProfiles) == 0 || gotState.State.CalibrationProfiles[0].Name != "Canon Laser A4" {
		t.Fatalf("decks and alignment settings survive restart: status=%d body=%s", r.Status, r.Body)
	}
	if st := srv.do(http.MethodGet, "/account/images/"+h1, nil, aliceRememberCookie, "", nil).Status; st != http.StatusOK {
		t.Fatalf("account artwork survives restart: expected 200, got %d", st)
	}

	// 10. Password change revokes other sessions while keeping current session valid
	if st := srv.do(http.MethodPost, "/account/password", map[string]any{"currentPassword": "wrong", "newPassword": "newpassword123"}, aliceRememberCookie, "", nil).Status; st != http.StatusUnauthorized {
		t.Fatalf("password change rejects wrong current password: expected 401, got %d", st)
	}
	if st := srv.do(http.MethodPost, "/account/password", map[string]any{"currentPassword": "password123", "newPassword": "newpassword123"}, aliceRememberCookie, "", nil).Status; st != http.StatusOK {
		t.Fatalf("password change succeeds: expected 200, got %d", st)
	}
	if !decodeJSON[struct {
		Authenticated bool `json:"authenticated"`
	}](t, srv.do(http.MethodGet, "/account/me", nil, aliceRememberCookie, "", nil).Body).Authenticated {
		t.Fatalf("current session must stay active after password change")
	}
	if decodeJSON[struct {
		Authenticated bool `json:"authenticated"`
	}](t, srv.do(http.MethodGet, "/account/me", nil, aliceSessionCookie, "", nil).Body).Authenticated {
		t.Fatalf("other sessions must be revoked after password change")
	}

	// 11. Logout revokes session server-side
	r = srv.do(http.MethodPost, "/account/logout", map[string]any{}, aliceRememberCookie, "", nil)
	if r.Status != http.StatusOK || !strings.Contains(r.Header.Get("Set-Cookie"), "Max-Age=0") {
		t.Fatalf("logout clears account cookie: status=%d set-cookie=%q", r.Status, r.Header.Get("Set-Cookie"))
	}
	if decodeJSON[struct {
		Authenticated bool `json:"authenticated"`
	}](t, srv.do(http.MethodGet, "/account/me", nil, aliceRememberCookie, "", nil).Body).Authenticated {
		t.Fatalf("logged out token must be rejected server-side")
	}

	// 12. Share token cannot access account API
	r = srv.do(http.MethodPost, "/shares", map[string]any{}, "", "", nil)
	if r.Status != http.StatusCreated {
		t.Fatalf("create share draft: expected 201, got %d (%s)", r.Status, r.Body)
	}
	tok := decodeJSON[struct {
		ID string `json:"id"`
	}](t, r.Body).ID
	r = srv.do(http.MethodPost, "/shares/"+tok+"/images", e2ePNG, "", "image/png", nil)
	hShare := decodeJSON[struct {
		Hash string `json:"hash"`
	}](t, r.Body).Hash
	pub := map[string]any{
		"app":     "proxy-press",
		"version": 1,
		"type":    "linked-deck",
		"deck": map[string]any{
			"name": "S",
			"entries": []map[string]any{
				{"qty": 1, "faces": []map[string]any{{"custom": "a"}}},
			},
		},
		"settings": map[string]any{},
		"images":   map[string]string{"a": hShare},
	}
	if st := srv.do(http.MethodPost, "/shares/"+tok, pub, "", "", nil).Status; st != http.StatusOK {
		t.Fatalf("publish share: expected 200, got %d", st)
	}
	if st := srv.do(http.MethodGet, "/share/"+tok+"/account/me", nil, "", "", nil).Status; st != http.StatusNotFound {
		t.Fatalf("share token cannot reach /account/me: expected 404, got %d", st)
	}

	// 13. Verify DB schema integrity and file permissions (0600 on Unix)
	dbFile := filepath.Join(cacheDir, "accounts.sqlite3")
	if runtime.GOOS != "windows" {
		info, err := os.Stat(dbFile)
		if err != nil {
			t.Fatalf("stat accounts.sqlite3: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("accounts.sqlite3 permissions: got %#o want 0600", perm)
		}
	}
	if userCount := querySQLiteInt(t, dbFile, "SELECT COUNT(*) FROM users"); userCount != 2 {
		t.Fatalf("expected 2 users persisted in accounts.sqlite3, got %d", userCount)
	}

	// 13b. Registration rate limit (10 registrations/hour per IP since restart)
	for idx := 0; idx < 10; idx++ {
		st := srv.do(http.MethodPost, "/account/register", map[string]any{
			"username": fmt.Sprintf("rateuser%d", idx),
			"password": "password123",
		}, "", "", nil).Status
		if st != http.StatusCreated {
			t.Fatalf("registration %d within limit: expected 201, got %d", idx+1, st)
		}
	}
	if st := srv.do(http.MethodPost, "/account/register", map[string]any{
		"username": "rateuser_over",
		"password": "password123",
	}, "", "", nil).Status; st != http.StatusTooManyRequests {
		t.Fatalf("11th registration from same IP must return 429, got %d", st)
	}
	srv.Stop()

	// 14. Verify server PASSWORD gate /login remember-me toggle + /account protection
	pwEnv := make(map[string]string, len(baseEnv))
	for k, v := range baseEnv {
		pwEnv[k] = v
	}
	pwEnv["PASSWORD"] = "site-secret"
	pwSrv := startServer(t, pwEnv, true)

	if st := pwSrv.do(http.MethodGet, "/account/me", nil, "", "", nil).Status; st != http.StatusUnauthorized {
		t.Fatalf("PASSWORD gate blocks /account/me when signed out: expected 401, got %d", st)
	}
	r = pwSrv.do(http.MethodGet, "/", nil, "", "", nil)
	if r.Status != http.StatusOK || r.Header.Get("Referrer-Policy") != "same-origin" {
		t.Fatalf("login page sends Referrer-Policy: same-origin: status=%d rp=%q", r.Status, r.Header.Get("Referrer-Policy"))
	}
	loginForm := []byte("password=site-secret")
	if st := pwSrv.do(http.MethodPost, "/login", loginForm, "", "application/x-www-form-urlencoded", map[string]string{"Origin": "https://evil.example"}).Status; st != http.StatusForbidden {
		t.Fatalf("cross-origin /login rejected: expected 403, got %d", st)
	}
	if st := pwSrv.do(http.MethodPost, "/login", loginForm, "", "application/x-www-form-urlencoded", map[string]string{"Origin": "null"}).Status; st != http.StatusForbidden {
		t.Fatalf("null-origin /login without Sec-Fetch-Site rejected: expected 403, got %d", st)
	}
	if st := pwSrv.do(http.MethodPost, "/login", loginForm, "", "application/x-www-form-urlencoded", map[string]string{"Origin": "null", "Sec-Fetch-Site": "cross-site"}).Status; st != http.StatusForbidden {
		t.Fatalf("null-origin cross-site /login rejected: expected 403, got %d", st)
	}
	if st := pwSrv.do(http.MethodPost, "/login", loginForm, "", "application/x-www-form-urlencoded", map[string]string{"Origin": "null", "Sec-Fetch-Site": "same-origin"}).Status; st != http.StatusSeeOther {
		t.Fatalf("null-origin same-origin /login accepted: expected 303, got %d", st)
	}
	// Remember unchecked on form -> session cookie (no Max-Age)
	r = pwSrv.do(http.MethodPost, "/login", []byte("password=site-secret&remember_present=1"), "", "application/x-www-form-urlencoded", nil)
	if r.Status != http.StatusSeeOther || strings.Contains(r.Header.Get("Set-Cookie"), "Max-Age=") {
		t.Fatalf("/login without remember sets session cookie: status=%d set-cookie=%q", r.Status, r.Header.Get("Set-Cookie"))
	}
	// Remember checked on form -> persistent cookie (with Max-Age)
	r = pwSrv.do(http.MethodPost, "/login", []byte("password=site-secret&remember_present=1&remember=1"), "", "application/x-www-form-urlencoded", nil)
	siteCookie, sc := firstCookiePair(t, r.Header)
	if r.Status != http.StatusSeeOther || !strings.Contains(sc, "Max-Age=") {
		t.Fatalf("/login with remember=1 sets persistent cookie: status=%d set-cookie=%q", r.Status, sc)
	}
	r = pwSrv.do(http.MethodGet, "/account/me", nil, siteCookie, "", nil)
	pwMe := decodeJSON[struct {
		AccountsEnabled bool `json:"accountsEnabled"`
	}](t, r.Body)
	if r.Status != http.StatusOK || !pwMe.AccountsEnabled {
		t.Fatalf("/account/me works after site PASSWORD gate: status=%d body=%s", r.Status, r.Body)
	}
	pwSrv.Stop()
}

func TestE2EDDoS(t *testing.T) {
	cacheDir := t.TempDir()

	retryAfterSeconds := func(hdr http.Header) int {
		v, err := strconv.Atoi(strings.TrimSpace(hdr.Get("Retry-After")))
		if err != nil {
			return 0
		}
		return v
	}

	// 1. Per-IP tiered rate limits, auto-ban, loopback /healthz exemption, URI/header limits, global circuit breaker
	// Use keep-alive transport here so receiving Connection: close proves the server explicitly set it on 429.
	srv1 := startServer(t, map[string]string{
		"CACHE":                 cacheDir,
		"TRUST_PROXY":           "private",
		"RATE_LIMIT_RPM":        "6",
		"RATE_LIMIT_API_RPM":    "3",
		"RATE_LIMIT_AUTH_RPM":   "2",
		"RATE_LIMIT_GLOBAL_RPM": "18",
		"DDOS_BAN_SECONDS":      "60",
		"DDOS_BAN_STRIKES":      "3",
		"SOCKET_TIMEOUT":        "2",
		"BODY_READ_TIMEOUT":     "2",
	}, false)

	ipA := map[string]string{"X-Forwarded-For": "203.0.113.10"}
	badLogin := map[string]string{"username": "nobody", "password": "wrongpassword"}

	// Auth bucket limit (2 burst) for client IP A
	for i := 0; i < 2; i++ {
		authResp := srv1.do(http.MethodPost, "/account/login", badLogin, "", "", ipA)
		if authResp.Status != http.StatusUnauthorized {
			t.Fatalf("auth request %d within burst: expected 401, got %d", i+1, authResp.Status)
		}
		if authResp.Close {
			t.Fatalf("auth request %d within burst unexpectedly closed keep-alive connection", i+1)
		}
	}
	r := srv1.do(http.MethodPost, "/account/login", badLogin, "", "", ipA)
	// Go's net/http client consumes the server's "Connection: close" header into resp.Close.
	if r.Status != http.StatusTooManyRequests || retryAfterSeconds(r.Header) < 1 || !r.Close {
		t.Fatalf("auth burst triggers 429 with Retry-After and Connection: close: status=%d retry=%q conn=%q close=%v",
			r.Status, r.Header.Get("Retry-After"), r.Header.Get("Connection"), r.Close)
	}
	rateErr := decodeJSON[struct {
		Name string `json:"name"`
	}](t, r.Body)
	if rateErr.Name != "Rate limited" {
		t.Fatalf("API 429 returns JSON error payload: got name=%q body=%s", rateErr.Name, r.Body)
	}

	// Auto-ban escalation after 3 strikes (1 strike above + 2 more -> 60s ban)
	_ = srv1.do(http.MethodPost, "/account/login", badLogin, "", "", ipA)
	r = srv1.do(http.MethodPost, "/account/login", badLogin, "", "", ipA)
	if r.Status != http.StatusTooManyRequests || retryAfterSeconds(r.Header) < 50 {
		t.Fatalf("repeated 429s trigger temporary IP ban: status=%d retry=%q", r.Status, r.Header.Get("Retry-After"))
	}
	r = srv1.do(http.MethodGet, "/", nil, "", "", ipA)
	if r.Status != http.StatusTooManyRequests || retryAfterSeconds(r.Header) < 50 {
		t.Fatalf("banned IP blocked on GET /: status=%d retry=%q", r.Status, r.Header.Get("Retry-After"))
	}

	// Different IP B is unaffected while IP A is banned
	ipB := map[string]string{"X-Forwarded-For": "203.0.113.20"}
	if st := srv1.do(http.MethodGet, "/account/me", nil, "", "", ipB).Status; st != http.StatusOK {
		t.Fatalf("other client IP stays unaffected while attacker IP is banned: expected 200, got %d", st)
	}

	// API bucket limit (3 burst) for client IP C
	ipC := map[string]string{"X-Forwarded-For": "203.0.113.30"}
	for i := 0; i < 3; i++ {
		if st := srv1.do(http.MethodGet, "/account/state", nil, "", "", ipC).Status; st != http.StatusUnauthorized {
			t.Fatalf("API request %d within API burst: expected 401, got %d", i+1, st)
		}
	}
	r = srv1.do(http.MethodGet, "/account/state", nil, "", "", ipC)
	if r.Status != http.StatusTooManyRequests || retryAfterSeconds(r.Header) < 1 {
		t.Fatalf("API burst triggers 429: status=%d retry=%q", r.Status, r.Header.Get("Retry-After"))
	}

	// Oversized URI (414) and too many headers (431)
	ipD := map[string]string{"X-Forwarded-For": "203.0.113.40"}
	if st := srv1.do(http.MethodGet, "/"+strings.Repeat("a", 4200), nil, "", "", ipD).Status; st != http.StatusRequestURITooLong {
		t.Fatalf("oversized URI rejected with 414: got %d", st)
	}
	manyHdrs := map[string]string{"X-Forwarded-For": "203.0.113.40"}
	for i := 0; i < 70; i++ {
		manyHdrs[fmt.Sprintf("X-Pad-%d", i)] = "1"
	}
	if st := srv1.do(http.MethodGet, "/account/me", nil, "", "", manyHdrs).Status; st != http.StatusRequestHeaderFieldsTooLarge {
		t.Fatalf("excessive header count rejected with 431: got %d", st)
	}

	// Global circuit breaker trips across distinct IPs
	tripped := false
	for i := 1; i <= 25; i++ {
		st := srv1.do(http.MethodGet, "/account/me", nil, "", "", map[string]string{
			"X-Forwarded-For": fmt.Sprintf("198.51.100.%d", i),
		}).Status
		if st == http.StatusTooManyRequests {
			tripped = true
			break
		}
	}
	if !tripped {
		t.Fatalf("global circuit breaker did not trip across distributed IPs")
	}

	// Loopback /healthz ALWAYS succeeds even when global limiter is exhausted
	if st := srv1.do(http.MethodGet, "/healthz", nil, "", "", nil).Status; st != http.StatusOK {
		t.Fatalf("loopback /healthz exempted from rate limit during flood: expected 200, got %d", st)
	}
	srv1.Stop()

	// 2. Per-IP concurrent socket cap and Slow-POST timeout (direct non-proxy mode)
	srv2 := startServer(t, map[string]string{
		"CACHE":                cacheDir,
		"TRUST_PROXY":          "",
		"RATE_LIMIT_MAX_CONNS": "2",
		"SOCKET_TIMEOUT":       "2",
		"BODY_READ_TIMEOUT":    "2",
	}, true)
	addr2 := fmt.Sprintf("127.0.0.1:%d", srv2.port)

	held := make([]net.Conn, 0, 2)
	cleanupHeld := func() {
		for _, conn := range held {
			_ = conn.Close()
		}
		held = nil
	}
	defer cleanupHeld()

	for i := 0; i < 2; i++ {
		conn, err := net.DialTimeout("tcp", addr2, 3*time.Second)
		if err != nil {
			t.Fatalf("open idle socket %d: %v", i+1, err)
		}
		held = append(held, conn)
	}
	// 3rd concurrent socket from same IP should be dropped once Accept tracks the 2 idle sockets
	dropped := false
	for i := 0; i < 20; i++ {
		if _, err := srv2.doErr(http.MethodGet, "/healthz", nil, "", "", nil, 2*time.Second); err != nil {
			dropped = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !dropped {
		t.Fatalf("3rd concurrent socket should be dropped when RATE_LIMIT_MAX_CONNS=2")
	}

	cleanupHeld()
	// Wait briefly for server to notice closed sockets and restore capacity
	restored := false
	for i := 0; i < 20; i++ {
		time.Sleep(50 * time.Millisecond)
		if resp, err := srv2.doErr(http.MethodGet, "/healthz", nil, "", "", nil, 2*time.Second); err == nil && resp.Status == http.StatusOK {
			restored = true
			break
		}
	}
	if !restored {
		t.Fatalf("connections not accepted again after idle sockets closed")
	}

	// Slow-POST body timeout -> 408 Request Timeout
	slowConn, err := net.DialTimeout("tcp", addr2, 6*time.Second)
	if err != nil {
		t.Fatalf("dial slow-post socket: %v", err)
	}
	defer slowConn.Close()
	_ = slowConn.SetDeadline(time.Now().Add(6 * time.Second))
	slowReq := "POST /account/login HTTP/1.1\r\n" +
		"Host: 127.0.0.1\r\n" +
		"Content-Type: application/json\r\n" +
		"Content-Length: 100\r\n\r\n" +
		"{\"u\":"
	if _, err := slowConn.Write([]byte(slowReq)); err != nil {
		t.Fatalf("write slow-post payload: %v", err)
	}
	var respBuf bytes.Buffer
	chunk := make([]byte, 4096)
	for {
		n, readErr := slowConn.Read(chunk)
		if n > 0 {
			respBuf.Write(chunk[:n])
			if bytes.Contains(respBuf.Bytes(), []byte("408")) {
				break
			}
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) && respBuf.Len() == 0 {
				t.Fatalf("read slow-post response: %v", readErr)
			}
			break
		}
	}
	_ = slowConn.Close()
	if !bytes.Contains(respBuf.Bytes(), []byte("408")) {
		t.Fatalf("Slow-POST expected 408 Request Timeout, got %q", respBuf.String())
	}
	srv2.Stop()

	// 3. RATE_LIMIT_ENABLED=0 cleanly disables rate limiting
	srv3 := startServer(t, map[string]string{
		"CACHE":              cacheDir,
		"RATE_LIMIT_ENABLED": "0",
		"RATE_LIMIT_RPM":     "1",
	}, true)
	for i := 0; i < 5; i++ {
		if st := srv3.do(http.MethodGet, "/account/me", nil, "", "", nil).Status; st != http.StatusOK {
			t.Fatalf("RATE_LIMIT_ENABLED=0 request %d: expected 200, got %d", i+1, st)
		}
	}
	srv3.Stop()
}
