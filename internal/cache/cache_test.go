// SPDX-License-Identifier: GPL-3.0-or-later

package cache

import (
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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
