// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"proxypress/internal/config"
)

// lockedBuffer is a bytes.Buffer safe for concurrent writes from the child
// process copier and reads from the test goroutine.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

var readyLineRe = regexp.MustCompile(`^PROXYPRESS_READY (http://127\.0\.0\.1:(\d+))$`)

func buildDesktopTestBinary(t *testing.T) string {
	t.Helper()
	binName := "proxypress-server"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	cmd := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, string(out))
	}
	return binPath
}

func createDesktopFixtureDir(t *testing.T) (appDir, assetsDir, cacheDir string) {
	t.Helper()
	root := t.TempDir()
	appDir = filepath.Join(root, "app")
	assetsDir = filepath.Join(root, "assets")
	cacheDir = filepath.Join(root, "cache")
	if err := os.MkdirAll(filepath.Join(assetsDir, "fonts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "proxy-press.html"), []byte(`<!doctype html><html><head><title>Proxy Press</title></head><body><script>window.desktop=1;</script></body></html>`), 0o644); err != nil {
		t.Fatal(err)
	}
	return appDir, assetsDir, cacheDir
}

func TestDesktopSidecarLifecycleAndRoutes(t *testing.T) {
	binPath := buildDesktopTestBinary(t)
	appDir, assetsDir, cacheDir := createDesktopFixtureDir(t)

	cmd := exec.Command(
		binPath,
		"--desktop",
		"--exit-on-stdin-eof",
		"--host", "127.0.0.1",
		"--port", "0",
		"--app-dir", appDir,
		"--assets-dir", assetsDir,
		"--cache-dir", cacheDir,
	)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr lockedBuffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		t.Fatalf("start desktop server: %v", err)
	}
	// Only this goroutine calls cmd.Wait, so cleanup and the test body never race on it.
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()
	var exited bool
	t.Cleanup(func() {
		_ = stdin.Close()
		if !exited {
			_ = cmd.Process.Kill()
			<-waitDone
		}
	})

	lineCh := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		if scanner.Scan() {
			lineCh <- scanner.Text()
		} else {
			lineCh <- ""
		}
	}()

	var readyLine string
	select {
	case readyLine = <-lineCh:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for PROXYPRESS_READY; stderr=%s", stderr.String())
	}
	m := readyLineRe.FindStringSubmatch(readyLine)
	if m == nil {
		t.Fatalf("unexpected ready line %q; stderr=%s", readyLine, stderr.String())
	}
	baseURL := m[1]

	transport := &http.Transport{}
	client := &http.Client{Timeout: 5 * time.Second, Transport: transport}
	defer transport.CloseIdleConnections()

	// Health check and app page work.
	resp, err := client.Get(baseURL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("unexpected /healthz: %d %q", resp.StatusCode, string(body))
	}

	resp, err = client.Get(baseURL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "window.desktop=1;") {
		t.Fatalf("unexpected /: %d %q", resp.StatusCode, string(body))
	}

	// Server-only routes return 404.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/shares"},
		{http.MethodPost, "/shares"},
		{http.MethodGet, "/account/me"},
		{http.MethodGet, "/art"},
		{http.MethodGet, "/login"},
		{http.MethodPost, "/logout"},
	} {
		req, err := http.NewRequest(tc.method, baseURL+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.method, tc.path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s %s expected 404 in desktop mode, got %d", tc.method, tc.path, resp.StatusCode)
		}
	}

	// Chunked POST to /sf/cards/collection reads body instead of rejecting missing Content-Length,
	// and enforces the 256 KB body cap with 413.
	sendChunked := func(path string, payload []byte) int {
		pr, pw := io.Pipe()
		go func() {
			_, _ = pw.Write(payload)
			_ = pw.Close()
		}()
		req, err := http.NewRequest(http.MethodPost, baseURL+path, pr)
		if err != nil {
			t.Fatal(err)
		}
		req.ContentLength = -1
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("chunked POST %s: %v", path, err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	if st := sendChunked("/sf/cards/collection", []byte(`{"identifiers":[]}`)); st != http.StatusBadRequest {
		t.Fatalf("expected 400 (parsed chunked JSON with empty identifiers), got %d", st)
	}
	if st := sendChunked("/sf/cards/collection", bytes.Repeat([]byte("x"), config.MaxBody+64)); st != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized chunked /sf/cards/collection, got %d", st)
	}

	// Closing stdin must trigger graceful shutdown with exit code 0. Idle
	// keep-alive connections are closed first so they cannot delay shutdown.
	client.CloseIdleConnections()
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-waitDone:
		exited = true
		if err != nil {
			t.Fatalf("expected clean exit on stdin EOF, got err=%v stderr=%s", err, stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("desktop server did not exit after stdin closed; stderr=%s", stderr.String())
	}
}

func TestDesktopBindFailureExitsNonZeroWithoutReadyLine(t *testing.T) {
	binPath := buildDesktopTestBinary(t)
	appDir, assetsDir, cacheDir := createDesktopFixtureDir(t)

	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	_, portStr, err := net.SplitHostPort(blocker.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(
		binPath,
		"--desktop",
		"--host", "127.0.0.1",
		"--port", portStr,
		"--app-dir", appDir,
		"--assets-dir", assetsDir,
		"--cache-dir", cacheDir,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	if err == nil {
		t.Fatal("expected non-zero exit when port is already occupied")
	}
	if strings.Contains(stdout.String(), "PROXYPRESS_READY") {
		t.Fatalf("should not emit PROXYPRESS_READY on bind failure, stdout=%q", stdout.String())
	}
}
