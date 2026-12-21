// SPDX-License-Identifier: GPL-3.0-or-later

package ratelimit

import (
	"fmt"
	"net"
	"testing"
	"time"

	"proxypress/internal/config"
)

func TestTierForRoute(t *testing.T) {
	cases := []struct {
		route  string
		method string
		want   Tier
	}{
		{"/login", "POST", TierAuth},
		{"/account/login", "POST", TierAuth},
		{"/account/register", "POST", TierAuth},
		{"/account/logout", "POST", TierAuth},
		{"/account/password", "POST", TierAuth},
		{"/sf/cards/named", "GET", TierAPI},
		{"/mpc/2/sources/", "GET", TierAPI},
		{"/suggest/sol-ring", "GET", TierAPI},
		{"/deck", "GET", TierAPI},
		{"/account/state", "GET", TierAPI},
		{"/shares", "POST", TierAPI},
		{"/shares", "GET", TierGeneral},
		{"/shares/abc", "POST", TierAPI},
		{"/shares/abc/images", "POST", TierGeneral},
		{"/art", "POST", TierAPI},
		{"/art/1/delete", "POST", TierAPI},
		{"/art/1/thumb", "POST", TierGeneral},
		{"/", "GET", TierGeneral},
	}
	for _, tc := range cases {
		if got := TierForRoute(tc.route, tc.method); got != tc.want {
			t.Errorf("TierForRoute(%q, %q) = %q, want %q", tc.route, tc.method, got, tc.want)
		}
	}
}

func TestRateLimiterTiersBanAndCircuitBreaker(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cfg := config.Default()
	cfg.RateLimitRPM = 6
	cfg.RateLimitAPIRPM = 3
	cfg.RateLimitAuthRPM = 2
	cfg.RateLimitGlobalRPM = 18
	cfg.DDoSBanSeconds = 60
	cfg.DDoSBanStrikes = 3

	rl := newRateLimiterWithClock(cfg, func() time.Time { return now })

	// Auth burst = 2
	for i := 0; i < 2; i++ {
		ok, _, banned := rl.Check("203.0.113.10", TierAuth)
		if !ok || banned {
			t.Fatalf("auth request %d should pass", i+1)
		}
	}
	// Strike 1
	ok, retry, banned := rl.Check("203.0.113.10", TierAuth)
	if ok || banned || retry < 1 {
		t.Fatalf("expected 429 strike 1, got ok=%v retry=%d banned=%v", ok, retry, banned)
	}
	// Strike 2
	ok, _, banned = rl.Check("203.0.113.10", TierAuth)
	if ok || banned {
		t.Fatalf("expected strike 2 without ban yet")
	}
	// Strike 3 -> ban
	ok, retry, banned = rl.Check("203.0.113.10", TierAuth)
	if ok || !banned || retry != 60 {
		t.Fatalf("expected 60s ban on strike 3, got ok=%v retry=%d banned=%v", ok, retry, banned)
	}
	if !rl.IsBanned("203.0.113.10") {
		t.Fatal("expected IsBanned=true")
	}
	// Banned IP blocked even on general tier
	if ok, _, banned = rl.Check("203.0.113.10", TierGeneral); ok || !banned {
		t.Fatalf("expected banned IP blocked on general tier")
	}
	// Unrelated IP remains unaffected
	if ok, _, _ = rl.Check("203.0.113.20", TierGeneral); !ok {
		t.Fatal("expected other IP to pass")
	}

	// Advance past ban
	now = now.Add(61 * time.Second)
	if rl.IsBanned("203.0.113.10") {
		t.Fatal("expected ban to expire after 61s")
	}

	// Global circuit breaker (burst = max(1, min(600, max(18/5, min(18, 10)))) = 10)
	tripped := false
	for i := 0; i < 25; i++ {
		ok, _, _ := rl.Check(fmt.Sprintf("198.51.100.%d", i+1), TierGeneral)
		if !ok {
			tripped = true
			break
		}
	}
	if !tripped {
		t.Fatal("expected global circuit breaker to trip")
	}
}

func TestFailureTracker(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	ft := NewFailureTracker(15*time.Minute, 3, 5, 4096)
	ft.nowFn = func() time.Time { return now }

	ft.Record("1.1.1.1")
	ft.Record("1.1.1.1")
	if ft.TooMany("1.1.1.1") {
		t.Fatal("2 failures should be under maxPerIP=3")
	}
	ft.Record("1.1.1.1")
	if !ft.TooMany("1.1.1.1") {
		t.Fatal("3 failures should trigger TooMany")
	}
	if ft.TooMany("2.2.2.2") {
		t.Fatal("2.2.2.2 should not be blocked yet")
	}
	ft.Record("2.2.2.2")
	ft.Record("3.3.3.3")
	if !ft.TooMany("4.4.4.4") {
		t.Fatal("global cap=5 should block all IPs")
	}

	now = now.Add(16 * time.Minute)
	if ft.TooMany("1.1.1.1") {
		t.Fatal("window expiry should clear failures")
	}
}

func TestConnListenerCap(t *testing.T) {
	cfg := config.Default()
	cfg.MaxConnsPerIP = 2
	cfg.MaxConnections = 8
	rl := NewRateLimiter(cfg)

	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ln := NewConnListener(rawLn, cfg, rl)
	defer ln.Close()

	accepted := make(chan net.Conn, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted <- c
		}
	}()

	c1, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
	if err != nil {
		t.Fatalf("dial 1: %v", err)
	}
	defer c1.Close()
	s1 := <-accepted

	c2, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
	if err != nil {
		t.Fatalf("dial 2: %v", err)
	}
	defer c2.Close()
	s2 := <-accepted

	// 3rd concurrent connection from 127.0.0.1 must be dropped by ConnListener.
	c3, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
	if err == nil {
		_ = c3.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		buf := make([]byte, 1)
		if _, rerr := c3.Read(buf); rerr == nil {
			t.Fatal("expected 3rd connection to be closed immediately")
		}
		_ = c3.Close()
	}

	_ = s1.Close()
	_ = s2.Close()
	_ = c1.Close()
	_ = c2.Close()

	// Wait briefly for Close() cleanup then ensure new connection succeeds.
	time.Sleep(50 * time.Millisecond)
	c4, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
	if err != nil {
		t.Fatalf("dial 4 after release failed: %v", err)
	}
	s4 := <-accepted
	_ = s4.Close()
	_ = c4.Close()
}

func TestShareRelayRoutesClassifiedAsAPI(t *testing.T) {
	tok := "abcdefghijklmnopqrstuvwxyzABCDEF"
	for _, sub := range []string{"/sf/cards/named", "/mpc/2/sources/", "/deck", "/suggest/sol-ring"} {
		route := "/share/" + tok + sub
		if got := TierForRoute(route, "GET"); got != TierAPI {
			t.Errorf("TierForRoute(%q) = %q, want %q", route, got, TierAPI)
		}
		if !IsAPIRoute(route) {
			t.Errorf("IsAPIRoute(%q) = false, want true", route)
		}
	}
	for _, route := range []string{"/share/" + tok, "/share/" + tok + "/", "/share/short/sf/cards/named", "/share/" + tok + "/other"} {
		if got := TierForRoute(route, "GET"); got != TierGeneral {
			t.Errorf("TierForRoute(%q) = %q, want %q", route, got, TierGeneral)
		}
	}
}
