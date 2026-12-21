// SPDX-License-Identifier: GPL-3.0-or-later

package cache

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"proxypress/internal/config"
)

func TestRawAndStringCachePersistence(t *testing.T) {
	dir := t.TempDir()
	c := NewWithLimits(dir, 1024*1024, 100, time.Hour)

	c.PutRaw("card", json.RawMessage(`{"name":"Sol Ring"}`))
	if got, ok := c.GetRaw("card", time.Hour); !ok || string(got) != `{"name":"Sol Ring"}` {
		t.Fatalf("raw cache miss: got=%s ok=%v", got, ok)
	}

	c.PutString("symbol", "<svg></svg>")
	if got, ok := c.GetString("symbol", time.Hour); !ok || got != "<svg></svg>" {
		t.Fatalf("string cache miss: got=%q ok=%v", got, ok)
	}

	reopened := NewWithLimits(dir, 1024*1024, 100, time.Hour)
	if got, ok := reopened.GetRaw("card", time.Hour); !ok || string(got) != `{"name":"Sol Ring"}` {
		t.Fatalf("disk raw cache miss: got=%s ok=%v", got, ok)
	}
}

func TestCacheExpiryAndSingleflight(t *testing.T) {
	c := NewWithLimits(t.TempDir(), 1024*1024, 100, time.Millisecond)
	c.PutString("short", "value")
	time.Sleep(5 * time.Millisecond)
	if _, ok := c.GetString("short", time.Millisecond); ok {
		t.Fatal("expired cache entry was returned")
	}

	var calls atomic.Int32
	var wg sync.WaitGroup
	results := make([]any, 8)
	for i := range results {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			value, err := c.Do("shared", func() (any, error) {
				calls.Add(1)
				time.Sleep(20 * time.Millisecond)
				return "coalesced", nil
			})
			if err == nil {
				results[index] = value
			}
		}(i)
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("expected 1 coalesced call, got %d", calls.Load())
	}
	for _, value := range results {
		if value != "coalesced" {
			t.Fatalf("unexpected singleflight result: %v", value)
		}
	}
}

func TestDiskCleanupKeepsFilesItDidNotWrite(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-48 * time.Hour)
	keep := []string{"accounts.sqlite3", "accounts.sqlite3-wal", "shares.sqlite3", "session.key"}
	for _, name := range keep {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, make([]byte, 4096), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	legacy := filepath.Join(dir, fmt.Sprintf("%064x.json", 1))
	if err := os.WriteFile(legacy, make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(legacy, old, old); err != nil {
		t.Fatal(err)
	}

	// Limits far below what the folder holds, so cleanup runs on every write.
	c := NewWithLimits(dir, 1024, 2, time.Hour)
	for i := 0; i < 10; i++ {
		c.PutString(fmt.Sprintf("card-%d", i), "value")
	}

	for _, name := range keep {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("cleanup deleted %s: %v", name, err)
		}
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy cache entry should have been removed, stat err=%v", err)
	}
}

func TestNewKeepsEntriesOutOfTheDataFolder(t *testing.T) {
	dir := t.TempDir()
	c := New(&config.Config{CacheDir: dir})
	if c.maxMemBytes != config.MemCacheBytes {
		t.Fatalf("expected maxMemBytes=%d, got %d", config.MemCacheBytes, c.maxMemBytes)
	}
	if c.maxDiskBytes >= 0 {
		t.Fatalf("expected unbounded disk bytes (<0), got %d", c.maxDiskBytes)
	}
	if c.maxFiles != config.DiskCacheFiles {
		t.Fatalf("expected maxFiles=%d, got %d", config.DiskCacheFiles, c.maxFiles)
	}
	if c.defaultTTL != config.CardTTL {
		t.Fatalf("expected defaultTTL=%v, got %v", config.CardTTL, c.defaultTTL)
	}
	c.PutString("card", "value")
	if _, err := os.Stat(filepath.Join(dir, "http", hashKey("card"))); err != nil {
		t.Fatalf("cache entry should be written under http/: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, hashKey("card"))); !os.IsNotExist(err) {
		t.Fatalf("cache entry should not be written beside the databases, stat err=%v", err)
	}
}

func TestSingleflightPanicSafe(t *testing.T) {
	c := NewWithLimits(t.TempDir(), 1024*1024, 100, time.Hour)

	started := make(chan struct{})
	release := make(chan struct{})
	leaderDone := make(chan any, 1)
	go func() {
		defer func() {
			leaderDone <- recover()
		}()
		_, _ = c.Do("boom", func() (any, error) {
			close(started)
			<-release
			panic("upstream panic")
		})
	}()

	<-started
	waiterDone := make(chan error, 1)
	go func() {
		_, err := c.Do("boom", func() (any, error) {
			return "unexpected", nil
		})
		waiterDone <- err
	}()
	// Give the waiter a moment to attach to the in-flight call.
	time.Sleep(15 * time.Millisecond)
	close(release)

	select {
	case recovered := <-leaderDone:
		if recovered != "upstream panic" {
			t.Fatalf("expected leader panic to propagate, got %v", recovered)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("leader timed out")
	}

	select {
	case err := <-waiterDone:
		if err == nil {
			t.Fatal("expected waiter to receive non-nil error after leader panic")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiter deadlocked after leader panic")
	}

	// Key must be removed from c.flights so subsequent calls succeed.
	val, err := c.Do("boom", func() (any, error) {
		return "recovered-ok", nil
	})
	if err != nil || val != "recovered-ok" {
		t.Fatalf("subsequent Do failed: val=%v err=%v", val, err)
	}
}

func TestOversizedItemSkipsMemoryButPersistsToDisk(t *testing.T) {
	dir := t.TempDir()
	c := NewWithLimits(dir, 512*1024, 100, time.Hour)

	c.PutString("small-1", "alpha")
	c.PutString("small-2", "beta")

	bigPayload := make([]byte, maxMemItemBytes+1024)
	for i := range bigPayload {
		bigPayload[i] = 'x'
	}
	c.PutRaw("giant", json.RawMessage(bigPayload))

	c.mu.Lock()
	_, hasSmall1 := c.memory["small-1"]
	_, hasSmall2 := c.memory["small-2"]
	_, hasGiant := c.memory["giant"]
	c.mu.Unlock()

	if !hasSmall1 || !hasSmall2 {
		t.Fatalf("oversized item evicted small entries from memory LRU: small1=%v small2=%v", hasSmall1, hasSmall2)
	}
	if hasGiant {
		t.Fatal("oversized item (>256 KB) should not be stored in memory LRU")
	}

	got, ok := c.GetRaw("giant", time.Hour)
	if !ok || len(got) != len(bigPayload) {
		t.Fatalf("oversized item should still persist on disk: ok=%v len=%d", ok, len(got))
	}
}

func TestPruneDiskTempFilesAndOrdering(t *testing.T) {
	dir := t.TempDir()
	c := NewWithLimits(dir, 1024*1024, 2, time.Hour)

	// Stale temp file (>1h old) should be removed; recent temp file should stay.
	staleTmp := filepath.Join(dir, ".cache-stale-123")
	freshTmp := filepath.Join(dir, ".cache-fresh-456")
	otherFile := filepath.Join(dir, "keep-me.txt")
	for _, p := range []string{staleTmp, freshTmp, otherFile} {
		if err := os.WriteFile(p, []byte("tmp"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	twoHoursAgo := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(staleTmp, twoHoursAgo, twoHoursAgo); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(otherFile, twoHoursAgo, twoHoursAgo); err != nil {
		t.Fatal(err)
	}

	// Write 3 cache entries with distinct mtimes so oldest is deterministic.
	for i, k := range []string{"k0", "k1", "k2"} {
		c.PutString(k, "val")
		ts := time.Now().Add(time.Duration(i-5) * time.Minute)
		if err := os.Chtimes(c.diskPath(k), ts, ts); err != nil {
			t.Fatal(err)
		}
	}

	// Second/third writes were throttled; explicit PruneDisk enforces maxFiles=2 and cleans stale temp.
	c.PruneDisk()

	if _, err := os.Stat(staleTmp); !os.IsNotExist(err) {
		t.Fatalf("stale temp file should be removed, err=%v", err)
	}
	if _, err := os.Stat(freshTmp); err != nil {
		t.Fatalf("fresh temp file should be kept, err=%v", err)
	}
	if _, err := os.Stat(otherFile); err != nil {
		t.Fatalf("non-cache file should be kept, err=%v", err)
	}
	if _, err := os.Stat(c.diskPath("k0")); !os.IsNotExist(err) {
		t.Fatalf("oldest cache entry k0 should be evicted, err=%v", err)
	}
	for _, k := range []string{"k1", "k2"} {
		if _, err := os.Stat(c.diskPath(k)); err != nil {
			t.Fatalf("newer cache entry %s should be kept, err=%v", k, err)
		}
	}
}

func TestDiskPromotionKeepsOriginalAge(t *testing.T) {
	dir := t.TempDir()
	c := NewWithLimits(dir, 1024*1024, 100, time.Hour)
	c.PutString("aged", "value")
	old := time.Now().Add(-40 * time.Minute)
	if err := os.Chtimes(c.diskPath("aged"), old, old); err != nil {
		t.Fatal(err)
	}

	reopened := NewWithLimits(dir, 1024*1024, 100, time.Hour)
	if got, ok := reopened.GetString("aged", time.Hour); !ok || got != "value" {
		t.Fatalf("expected disk hit, got %q ok=%v", got, ok)
	}
	reopened.mu.Lock()
	created := reopened.memory["aged"].createdAt
	reopened.mu.Unlock()
	if created.Sub(old).Abs() > time.Second {
		t.Fatalf("promoted entry createdAt = %v, want disk mtime %v", created, old)
	}
	// 40 minutes old with a 30 minute TTL must now miss in memory as well.
	if _, ok := reopened.GetString("aged", 30*time.Minute); ok {
		t.Fatal("promoted entry outlived its original TTL")
	}
}
