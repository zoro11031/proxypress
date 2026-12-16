// SPDX-License-Identifier: GPL-3.0-or-later

// Package ratelimit implements Layer-7 token-bucket rate limiting, auto-ban
// strike tracking, failure window tracking, and concurrent connection caps.
package ratelimit

import (
	"container/list"
	"net"
	"strings"
	"sync"
	"time"

	"proxypress/internal/config"
)

const (
	MaxFailureIPs = 4096
	MaxRateIPs    = 8192
)

// Tier identifies a rate-limit bucket tier.
type Tier string

const (
	TierGeneral Tier = "general"
	TierAPI     Tier = "api"
	TierAuth    Tier = "auth"
)

// TierForRoute maps an HTTP route and method to its rate-limit tier.
func TierForRoute(route, method string) Tier {
	switch route {
	case "/login", "/logout", "/account/login", "/account/register", "/account/logout", "/account/password":
		return TierAuth
	}
	if strings.HasPrefix(route, "/sf/") ||
		strings.HasPrefix(route, "/mpc/") ||
		strings.HasPrefix(route, "/suggest/") ||
		route == "/deck" ||
		route == "/account/state" {
		return TierAPI
	}
	if method == "POST" {
		if route == "/shares" || route == "/art" ||
			(strings.HasPrefix(route, "/shares/") && !strings.HasSuffix(route, "/images")) ||
			(strings.HasPrefix(route, "/art/") && strings.HasSuffix(route, "/delete")) {
			return TierAPI
		}
	}
	return TierGeneral
}

// IsAPIRoute reports whether a 429 response for route should be JSON-formatted.
func IsAPIRoute(route string) bool {
	for _, prefix := range []string{"/mpc/", "/assets/", "/deck", "/sym/", "/sf/", "/shares", "/art", "/account", "/suggest/"} {
		if strings.HasPrefix(route, prefix) {
			return true
		}
	}
	return false
}

func tierBurst(rpm, capVal, div int) int {
	return max(1, min(capVal, max(rpm/div, min(rpm, 10))))
}

type tierSpec struct {
	rpm   float64
	burst float64
}

type bucketKey struct {
	ip   string
	tier Tier
}

type bucketEntry struct {
	key    bucketKey
	tokens float64
	last   time.Time
}

type strikeEntry struct {
	ip    string
	times []time.Time
}

type banEntry struct {
	ip    string
	until time.Time
}

type lruMap[K comparable, V any] struct {
	cap   int
	order *list.List
	items map[K]*list.Element
}

func newLRUMap[K comparable, V any](capacity int) *lruMap[K, V] {
	return &lruMap[K, V]{
		cap:   capacity,
		order: list.New(),
		items: make(map[K]*list.Element),
	}
}

func (m *lruMap[K, V]) get(k K) (V, bool) {
	el, ok := m.items[k]
	if !ok {
		var zero V
		return zero, false
	}
	return el.Value.(V), true
}

func (m *lruMap[K, V]) getAndTouch(k K) (V, bool) {
	el, ok := m.items[k]
	if !ok {
		var zero V
		return zero, false
	}
	m.order.MoveToBack(el)
	return el.Value.(V), true
}

func (m *lruMap[K, V]) set(k K, v V) {
	if el, ok := m.items[k]; ok {
		el.Value = v
		m.order.MoveToBack(el)
		return
	}
	el := m.order.PushBack(v)
	m.items[k] = el
	if m.order.Len() > m.cap {
		front := m.order.Front()
		if front != nil {
			m.order.Remove(front)
			// Caller provides key extractor if needed, or we store pair.
		}
	}
}

func (m *lruMap[K, V]) del(k K) {
	if el, ok := m.items[k]; ok {
		m.order.Remove(el)
		delete(m.items, k)
	}
}

type kvPair[K comparable, V any] struct {
	key K
	val V
}

type keyedLRU[K comparable, V any] struct {
	cap   int
	order *list.List
	items map[K]*list.Element
}

func newKeyedLRU[K comparable, V any](capacity int) *keyedLRU[K, V] {
	return &keyedLRU[K, V]{
		cap:   capacity,
		order: list.New(),
		items: make(map[K]*list.Element),
	}
}

func (m *keyedLRU[K, V]) get(k K) (V, bool) {
	el, ok := m.items[k]
	if !ok {
		var zero V
		return zero, false
	}
	return el.Value.(kvPair[K, V]).val, true
}

func (m *keyedLRU[K, V]) touch(k K) (V, bool) {
	el, ok := m.items[k]
	if !ok {
		var zero V
		return zero, false
	}
	m.order.MoveToBack(el)
	return el.Value.(kvPair[K, V]).val, true
}

func (m *keyedLRU[K, V]) put(k K, v V) {
	if el, ok := m.items[k]; ok {
		el.Value = kvPair[K, V]{key: k, val: v}
		m.order.MoveToBack(el)
		return
	}
	el := m.order.PushBack(kvPair[K, V]{key: k, val: v})
	m.items[k] = el
	for m.order.Len() > m.cap {
		front := m.order.Front()
		if front == nil {
			break
		}
		m.order.Remove(front)
		delete(m.items, front.Value.(kvPair[K, V]).key)
	}
}

func (m *keyedLRU[K, V]) del(k K) {
	if el, ok := m.items[k]; ok {
		m.order.Remove(el)
		delete(m.items, k)
	}
}

// RateLimiter enforces per-IP tiered token buckets, a global circuit breaker,
// and temporary IP auto-bans.
type RateLimiter struct {
	mu          sync.Mutex
	enabled     bool
	banSeconds  int
	banStrikes  int
	tiers       map[Tier]tierSpec
	globalRPM   float64
	globalBurst float64
	globalTok   float64
	globalLast  time.Time
	buckets     *keyedLRU[bucketKey, *bucketEntry]
	strikes     *keyedLRU[string, []time.Time]
	bans        *keyedLRU[string, time.Time]
	nowFn       func() time.Time
}

// NewRateLimiter constructs a RateLimiter from cfg.
func NewRateLimiter(cfg config.Config) *RateLimiter {
	return newRateLimiterWithClock(cfg, time.Now)
}

func newRateLimiterWithClock(cfg config.Config, nowFn func() time.Time) *RateLimiter {
	now := nowFn()
	gBurst := float64(tierBurst(cfg.RateLimitGlobalRPM, 600, 5))
	return &RateLimiter{
		enabled:    cfg.RateLimitEnabled,
		banSeconds: cfg.DDoSBanSeconds,
		banStrikes: max(1, cfg.DDoSBanStrikes),
		tiers: map[Tier]tierSpec{
			TierGeneral: {rpm: float64(cfg.RateLimitRPM), burst: float64(tierBurst(cfg.RateLimitRPM, 200, 3))},
			TierAPI:     {rpm: float64(cfg.RateLimitAPIRPM), burst: float64(tierBurst(cfg.RateLimitAPIRPM, 60, 3))},
			TierAuth:    {rpm: float64(cfg.RateLimitAuthRPM), burst: float64(max(1, min(25, cfg.RateLimitAuthRPM)))},
		},
		globalRPM:   float64(cfg.RateLimitGlobalRPM),
		globalBurst: gBurst,
		globalTok:   gBurst,
		globalLast:  now,
		buckets:     newKeyedLRU[bucketKey, *bucketEntry](MaxRateIPs * 3),
		strikes:     newKeyedLRU[string, []time.Time](MaxRateIPs),
		bans:        newKeyedLRU[string, time.Time](MaxRateIPs),
		nowFn:       nowFn,
	}
}

// IsBanned reports whether ip is currently under a temporary DDoS ban.
func (rl *RateLimiter) IsBanned(ip string) bool {
	if !rl.enabled || rl.banSeconds <= 0 {
		return false
	}
	now := rl.nowFn()
	rl.mu.Lock()
	defer rl.mu.Unlock()
	until, ok := rl.bans.get(ip)
	if !ok {
		return false
	}
	if until.After(now) {
		return true
	}
	rl.bans.del(ip)
	return false
}

func (rl *RateLimiter) refillAndTake(key bucketKey, spec tierSpec, now time.Time) (bool, int) {
	rate := spec.rpm / 60.0
	entry, ok := rl.buckets.touch(key)
	var tokens float64
	if !ok {
		tokens = spec.burst
	} else {
		elapsed := max(0.0, now.Sub(entry.last).Seconds())
		tokens = min(spec.burst, entry.tokens+elapsed*rate)
	}
	if tokens < 1.0 {
		rl.buckets.put(key, &bucketEntry{key: key, tokens: tokens, last: now})
		return false, max(1, int((1.0-tokens)/rate)+1)
	}
	rl.buckets.put(key, &bucketEntry{key: key, tokens: tokens - 1.0, last: now})
	return true, 0
}

func (rl *RateLimiter) recordStrike(ip string, now time.Time) bool {
	if rl.banSeconds <= 0 {
		return false
	}
	prev, _ := rl.strikes.get(ip)
	hist := make([]time.Time, 0, len(prev)+1)
	for _, ts := range prev {
		if now.Sub(ts) < 60*time.Second {
			hist = append(hist, ts)
		}
	}
	hist = append(hist, now)
	if len(hist) >= rl.banStrikes {
		rl.bans.put(ip, now.Add(time.Duration(rl.banSeconds)*time.Second))
		rl.strikes.del(ip)
		return true
	}
	rl.strikes.put(ip, hist)
	return false
}

// Check evaluates rate limits for ip at tier and returns (allowed, retryAfterSeconds, banned).
func (rl *RateLimiter) Check(ip string, tier Tier) (bool, int, bool) {
	if !rl.enabled {
		return true, 0, false
	}
	now := rl.nowFn()
	rl.mu.Lock()
	defer rl.mu.Unlock()

	if until, ok := rl.bans.get(ip); ok {
		if until.After(now) {
			return false, max(1, int(until.Sub(now).Seconds())+1), true
		}
		rl.bans.del(ip)
	}

	gRate := rl.globalRPM / 60.0
	gElapsed := max(0.0, now.Sub(rl.globalLast).Seconds())
	gTokens := min(rl.globalBurst, rl.globalTok+gElapsed*gRate)
	if gTokens < 1.0 {
		rl.globalTok = gTokens
		rl.globalLast = now
		return false, max(1, int((1.0-gTokens)/gRate)+1), false
	}

	spec, ok := rl.tiers[tier]
	if !ok {
		spec = rl.tiers[TierGeneral]
	}
	allowed, retry := rl.refillAndTake(bucketKey{ip: ip, tier: tier}, spec, now)
	if !allowed {
		banned := rl.recordStrike(ip, now)
		if banned {
			return false, rl.banSeconds, true
		}
		return false, retry, false
	}

	if tier != TierGeneral {
		genSpec := rl.tiers[TierGeneral]
		okGen, retryGen := rl.refillAndTake(bucketKey{ip: ip, tier: TierGeneral}, genSpec, now)
		if !okGen {
			banned := rl.recordStrike(ip, now)
			if banned {
				return false, rl.banSeconds, true
			}
			return false, retryGen, false
		}
	}

	rl.globalTok = gTokens - 1.0
	rl.globalLast = now
	return true, 0, false
}

// FailureTracker enforces sliding-window per-IP and global event limits
// (used for failed logins/auth and account registrations).
type FailureTracker struct {
	mu        sync.Mutex
	window    time.Duration
	maxPerIP  int
	maxGlobal int
	items     *keyedLRU[string, []time.Time]
	nowFn     func() time.Time
}

// NewFailureTracker returns a sliding-window FailureTracker.
func NewFailureTracker(window time.Duration, maxPerIP, maxGlobal, maxIPs int) *FailureTracker {
	return &FailureTracker{
		window:    window,
		maxPerIP:  maxPerIP,
		maxGlobal: maxGlobal,
		items:     newKeyedLRU[string, []time.Time](maxIPs),
		nowFn:     time.Now,
	}
}

func (ft *FailureTracker) pruneLocked(now time.Time) int {
	total := 0
	var toDelete []string
	for el := ft.items.order.Front(); el != nil; el = el.Next() {
		pair := el.Value.(kvPair[string, []time.Time])
		kept := pair.val[:0]
		for _, ts := range pair.val {
			if now.Sub(ts) < ft.window {
				kept = append(kept, ts)
			}
		}
		if len(kept) == 0 {
			toDelete = append(toDelete, pair.key)
		} else {
			el.Value = kvPair[string, []time.Time]{key: pair.key, val: kept}
			total += len(kept)
		}
	}
	for _, k := range toDelete {
		ft.items.del(k)
	}
	return total
}

// TooMany reports whether ip or global failures exceed configured thresholds.
func (ft *FailureTracker) TooMany(ip string) bool {
	now := ft.nowFn()
	ft.mu.Lock()
	defer ft.mu.Unlock()
	total := ft.pruneLocked(now)
	perIP, _ := ft.items.get(ip)
	return len(perIP) >= ft.maxPerIP || total >= ft.maxGlobal
}

// Record logs a new event for ip.
func (ft *FailureTracker) Record(ip string) {
	now := ft.nowFn()
	ft.mu.Lock()
	defer ft.mu.Unlock()
	prev, _ := ft.items.touch(ip)
	updated := append(prev, now)
	ft.items.put(ip, updated)
}

// ConnListener wraps a net.Listener to enforce global connection caps,
// per-IP concurrent socket caps, and early drops for banned IPs.
type ConnListener struct {
	net.Listener
	cfg     config.Config
	rl      *RateLimiter
	slots   chan struct{}
	mu      sync.Mutex
	ipConns map[string]int
}

// NewConnListener wraps ln with connection limits from cfg and ban checks from rl.
func NewConnListener(ln net.Listener, cfg config.Config, rl *RateLimiter) *ConnListener {
	return &ConnListener{
		Listener: ln,
		cfg:      cfg,
		rl:       rl,
		slots:    make(chan struct{}, max(1, cfg.MaxConnections)),
		ipConns:  make(map[string]int),
	}
}

func (l *ConnListener) releaseIP(peer string) {
	if peer == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if cur := l.ipConns[peer]; cur <= 1 {
		delete(l.ipConns, peer)
	} else {
		l.ipConns[peer] = cur - 1
	}
}

// Accept waits for and returns the next permitted connection, dropping banned or
// over-cap connections immediately.
func (l *ConnListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		peer := ""
		if conn.RemoteAddr() != nil {
			peer = config.ExtractPeerIP(conn.RemoteAddr().String())
		}
		trackIP := l.cfg.RateLimitEnabled && peer != "" && !l.cfg.TrustProxy.IsTrustedProxyIP(peer)
		if trackIP && !config.IsLoopback(peer) && l.rl != nil && l.rl.IsBanned(peer) {
			dropConn(conn)
			continue
		}
		if trackIP {
			l.mu.Lock()
			cur := l.ipConns[peer]
			if cur >= l.cfg.MaxConnsPerIP {
				l.mu.Unlock()
				dropConn(conn)
				continue
			}
			l.ipConns[peer] = cur + 1
			l.mu.Unlock()
		}
		select {
		case l.slots <- struct{}{}:
		default:
			if trackIP {
				l.releaseIP(peer)
			}
			dropConn(conn)
			continue
		}
		return &trackedConn{
			Conn:     conn,
			listener: l,
			peer:     peer,
			trackIP:  trackIP,
		}, nil
	}
}

func dropConn(conn net.Conn) {
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetLinger(0)
	}
	_ = conn.Close()
}

type trackedConn struct {
	net.Conn
	listener *ConnListener
	peer     string
	trackIP  bool
	once     sync.Once
}

func (c *trackedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() {
		<-c.listener.slots
		if c.trackIP {
			c.listener.releaseIP(c.peer)
		}
	})
	return err
}
