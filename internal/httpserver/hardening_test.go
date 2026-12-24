// SPDX-License-Identifier: GPL-3.0-or-later

package httpserver

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"proxypress/internal/config"
)

func TestStalledUnreadBodyReleasesConnection(t *testing.T) {
	_, ts := setupTestEnv(t, func(c *config.Config) { c.BodyReadTimeout = 300 * time.Millisecond })
	for _, path := range []string{"/nope", "/account/state", "/account/login", "/mpc/nope"} {
		c, err := net.Dial("tcp", ts.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fmt.Fprintf(c, "POST %s HTTP/1.1\r\nHost: x\r\nContent-Length: 100\r\n\r\nab", path)
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, err = io.ReadAll(c)
		_ = c.Close()
		if ne, ok := err.(net.Error); ok && ne.Timeout() {
			t.Errorf("POST %s: connection still open long after the body deadline", path)
		}
	}
}

func TestSignedOutStateUploadIsRefusedBeforeParsing(t *testing.T) {
	_, ts := setupTestEnv(t, nil)
	// Invalid JSON would be a 400 if the body were parsed first.
	body := []byte(strings.Repeat("x", 1<<20))
	resp, _ := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/account/state", body, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}
}

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	write time.Time
}

func (d *deadlineRecorder) SetWriteDeadline(at time.Time) error {
	d.write = at
	return nil
}

func TestResponsesHaveSizeScaledWriteDeadline(t *testing.T) {
	h, _ := setupTestEnv(t, nil)
	for _, size := range []int{0, 20 * 1024 * 1024} {
		rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		h.send(rec, httptest.NewRequest(http.MethodGet, "/", nil), http.StatusOK, make([]byte, size), "text/plain")
		got := time.Until(rec.write)
		want := responseWriteGrace + time.Duration(size/minResponseBytesSec)*time.Second
		if got < want-5*time.Second || got > want+5*time.Second {
			t.Errorf("%d bytes: write deadline in %v, want about %v", size, got, want)
		}
	}
}

func TestSignInLimitCoversIPv6Network(t *testing.T) {
	_, ts := setupTestEnv(t, func(c *config.Config) {
		c.Password = "site-secret"
		c.TrustProxy = config.ParseProxyTrust("private")
	})
	login := func(ip string) int {
		resp, _ := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/login", []byte("password=wrong"), map[string]string{"X-Forwarded-For": ip})
		return resp.StatusCode
	}
	for i := 1; i <= 8; i++ {
		if got := login(fmt.Sprintf("2001:db8:1:2::%x", i)); got != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d", i, got)
		}
	}
	if got := login("2001:db8:1:2::ffff"); got != http.StatusTooManyRequests {
		t.Fatalf("new address in the same /64: expected 429, got %d", got)
	}
	if got := login("2001:db8:1:3::1"); got != http.StatusUnauthorized {
		t.Fatalf("different /64: expected 401, got %d", got)
	}
}
