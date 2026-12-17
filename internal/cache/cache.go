// SPDX-License-Identifier: GPL-3.0-or-later

// Package cache provides in-memory and persistent caching for upstream responses.
package cache

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"proxypress/internal/config"
)

type entry struct {
	key       string
	raw       []byte
	createdAt time.Time
	element   *list.Element
}

type flightCall struct {
	done chan struct{}
	val  any
	err  error
}

// Cache combines a bounded memory cache with a persistent disk cache and
// per-key singleflight request coalescing.
type Cache struct {
	dir        string
	maxBytes   int64
	maxFiles   int
	defaultTTL time.Duration

	mu       sync.Mutex
	memory   map[string]*entry
	lru      *list.List
	memBytes int64

	flightsMu sync.Mutex
	flights   map[string]*flightCall
}

// New constructs a cache using the server configuration. Cache entries live in
// their own subfolder: CacheDir also holds accounts.sqlite3, shares.sqlite3 and
// session.key, and the size cleanup must never reach those.
func New(cfg *config.Config) *Cache {
	return NewWithLimits(filepath.Join(cfg.CacheDir, "http"), config.MemCacheBytes, config.DiskCacheFiles, 24*time.Hour)
}

// NewWithLimits constructs a cache with explicit memory/disk limits.
func NewWithLimits(dir string, maxBytes int64, maxFiles int, defaultTTL time.Duration) *Cache {
	if maxBytes < 0 {
		maxBytes = 0
	}
	if maxFiles < 0 {
		maxFiles = 0
	}
	if defaultTTL <= 0 {
		defaultTTL = time.Hour
	}
	_ = os.MkdirAll(dir, 0o755)
	return &Cache{
		dir:        dir,
		maxBytes:   maxBytes,
		maxFiles:   maxFiles,
		defaultTTL: defaultTTL,
		memory:     make(map[string]*entry),
		lru:        list.New(),
		flights:    make(map[string]*flightCall),
	}
}

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// isCacheEntryName reports whether name is a cache entry: 64 lowercase hex
// characters, or the same with the ".json" suffix the Python server used.
func isCacheEntryName(name string) bool {
	name = strings.TrimSuffix(name, ".json")
	if len(name) != 64 {
		return false
	}
	for _, r := range name {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func (c *Cache) diskPath(key string) string {
	return filepath.Join(c.dir, hashKey(key))
}

func (c *Cache) memoryGet(key string, ttl time.Duration) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.memory[key]
	if !ok {
		return nil, false
	}
	if ttl > 0 && time.Since(e.createdAt) > ttl {
		c.removeMemoryLocked(e)
		return nil, false
	}
	c.lru.MoveToFront(e.element)
	return append([]byte(nil), e.raw...), true
}

func (c *Cache) removeMemoryLocked(e *entry) {
	delete(c.memory, e.key)
	c.lru.Remove(e.element)
	c.memBytes -= int64(len(e.raw))
}

func (c *Cache) memoryPut(key string, raw []byte) {
	raw = append([]byte(nil), raw...)
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.memory[key]; ok {
		c.memBytes -= int64(len(e.raw))
		e.raw = raw
		e.createdAt = time.Now()
		c.memBytes += int64(len(e.raw))
		c.lru.MoveToFront(e.element)
	} else {
		e = &entry{
			key:       key,
			raw:       raw,
			createdAt: time.Now(),
		}
		e.element = c.lru.PushFront(e)
		c.memory[key] = e
		c.memBytes += int64(len(e.raw))
	}
	for c.memBytes > c.maxBytes && c.lru.Len() > 0 {
		c.removeMemoryLocked(c.lru.Back().Value.(*entry))
	}
}

func (c *Cache) diskGet(key string, ttl time.Duration) ([]byte, bool) {
	path := c.diskPath(key)
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return nil, false
	}
	if ttl > 0 && time.Since(info.ModTime()) > ttl {
		_ = os.Remove(path)
		return nil, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return raw, true
}

func (c *Cache) diskPut(key string, raw []byte) {
	if c.dir == "" {
		return
	}
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return
	}
	path := c.diskPath(key)
	tmp, err := os.CreateTemp(c.dir, ".cache-*")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		_ = tmp.Close()
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		return
	}
	if err := tmp.Sync(); err != nil {
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		return
	}
	ok = true
	c.cleanupDisk()
}

func (c *Cache) cleanupDisk() {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	type fileInfo struct {
		path    string
		modTime time.Time
		size    int64
	}
	files := make([]fileInfo, 0, len(entries))
	var total int64
	for _, de := range entries {
		// The cache shares its folder with accounts.sqlite3, shares.sqlite3 and
		// session.key. Only files this cache wrote may be deleted.
		if de.IsDir() || !isCacheEntryName(de.Name()) {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		files = append(files, fileInfo{filepath.Join(c.dir, de.Name()), info.ModTime(), info.Size()})
		total += info.Size()
	}
	for i := 0; i < len(files); i++ {
		for j := i + 1; j < len(files); j++ {
			if files[j].modTime.Before(files[i].modTime) {
				files[i], files[j] = files[j], files[i]
			}
		}
	}
	for (len(files) > c.maxFiles && c.maxFiles >= 0) || (total > c.maxBytes && c.maxBytes >= 0) {
		if len(files) == 0 {
			break
		}
		old := files[0]
		files = files[1:]
		_ = os.Remove(old.path)
		total -= old.size
	}
}

// GetRaw retrieves a JSON raw message from memory or disk.
func (c *Cache) GetRaw(key string, ttl time.Duration) (json.RawMessage, bool) {
	if raw, ok := c.memoryGet(key, ttl); ok {
		return json.RawMessage(raw), true
	}
	raw, ok := c.diskGet(key, ttl)
	if !ok {
		return nil, false
	}
	c.memoryPut(key, raw)
	return json.RawMessage(raw), true
}

// PutRaw stores a JSON raw message.
func (c *Cache) PutRaw(key string, raw json.RawMessage) {
	c.memoryPut(key, raw)
	c.diskPut(key, raw)
}

// GetString retrieves a string from memory or disk.
func (c *Cache) GetString(key string, ttl time.Duration) (string, bool) {
	if raw, ok := c.memoryGet(key, ttl); ok {
		return string(raw), true
	}
	raw, ok := c.diskGet(key, ttl)
	if !ok {
		return "", false
	}
	c.memoryPut(key, raw)
	return string(raw), true
}

// PutString stores a string.
func (c *Cache) PutString(key string, value string) {
	raw := []byte(value)
	c.memoryPut(key, raw)
	c.diskPut(key, raw)
}

// Do runs fn once for concurrent callers waiting on the same key.
func (c *Cache) Do(key string, fn func() (any, error)) (any, error) {
	c.flightsMu.Lock()
	if call, ok := c.flights[key]; ok {
		c.flightsMu.Unlock()
		<-call.done
		return call.val, call.err
	}
	call := &flightCall{done: make(chan struct{})}
	c.flights[key] = call
	c.flightsMu.Unlock()

	call.val, call.err = fn()
	close(call.done)

	c.flightsMu.Lock()
	delete(c.flights, key)
	c.flightsMu.Unlock()
	return call.val, call.err
}
