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
	c.PutString("card", "value")
	if _, err := os.Stat(filepath.Join(dir, "http", hashKey("card"))); err != nil {
		t.Fatalf("cache entry should be written under http/: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, hashKey("card"))); !os.IsNotExist(err) {
		t.Fatalf("cache entry should not be written beside the databases, stat err=%v", err)
	}
}
