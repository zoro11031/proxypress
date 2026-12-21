// SPDX-License-Identifier: GPL-3.0-or-later

// Package cache provides in-memory and persistent caching for upstream responses.
package cache

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"proxypress/internal/config"
)

const (
	maxMemItemBytes       = 256 * 1024
	defaultDiskPruneEvery = 500
	defaultDiskPruneIntv  = time.Hour
	staleTempFileAge      = time.Hour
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
	dir           string
	maxMemBytes   int64
	maxDiskBytes  int64
	maxFiles      int
	defaultTTL    time.Duration
	pruneEvery    int
	pruneInterval time.Duration

	mu       sync.Mutex
	memory   map[string]*entry
	lru      *list.List
	memBytes int64

	flightsMu sync.Mutex
	flights   map[string]*flightCall

	pruneMu          sync.Mutex
	lastPrune        time.Time
	writesSincePrune int
}

// New constructs a cache using the server configuration. Cache entries live in
// their own subfolder: CacheDir also holds accounts.sqlite3, shares.sqlite3 and
// session.key, and the size cleanup must never reach those.
func New(cfg *config.Config) *Cache {
	return newCache(
		filepath.Join(cfg.CacheDir, "http"),
		config.MemCacheBytes,
		-1,
		config.DiskCacheFiles,
		config.CardTTL,
		defaultDiskPruneEvery,
		defaultDiskPruneIntv,
	)
}

// NewWithLimits constructs a cache with explicit memory/disk limits.
func NewWithLimits(dir string, maxBytes int64, maxFiles int, defaultTTL time.Duration) *Cache {
	if maxBytes < 0 {
		maxBytes = 0
	}
	if maxFiles < 0 {
		maxFiles = 0
	}
	return newCache(dir, maxBytes, maxBytes, maxFiles, defaultTTL, defaultDiskPruneEvery, defaultDiskPruneIntv)
}

func newCache(dir string, maxMemBytes, maxDiskBytes int64, maxFiles int, defaultTTL time.Duration, pruneEvery int, pruneInterval time.Duration) *Cache {
	if maxMemBytes < 0 {
		maxMemBytes = 0
	}
	if defaultTTL <= 0 {
		defaultTTL = time.Hour
	}
	if pruneEvery <= 0 {
		pruneEvery = defaultDiskPruneEvery
	}
	if pruneInterval <= 0 {
		pruneInterval = defaultDiskPruneIntv
	}
	_ = os.MkdirAll(dir, 0o755)
	return &Cache{
		dir:           dir,
		maxMemBytes:   maxMemBytes,
		maxDiskBytes:  maxDiskBytes,
		maxFiles:      maxFiles,
		defaultTTL:    defaultTTL,
		pruneEvery:    pruneEvery,
		pruneInterval: pruneInterval,
		memory:        make(map[string]*entry),
		lru:           list.New(),
		flights:       make(map[string]*flightCall),
	}
}

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// isCacheEntryName reports whether name is a cache entry: 64 lowercase hex
// characters, or the same with a legacy ".json" suffix.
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
	c.memoryPutAt(key, raw, time.Now())
}

// memoryPutAt stores raw with an explicit creation time so entries promoted
// from disk keep their original age instead of restarting the TTL.
func (c *Cache) memoryPutAt(key string, raw []byte, createdAt time.Time) {
	// Skip oversized items so a single large payload cannot evict the whole memory LRU.
	if int64(len(raw)) > maxMemItemBytes || int64(len(raw)) > c.maxMemBytes {
		c.mu.Lock()
		if e, ok := c.memory[key]; ok {
			c.removeMemoryLocked(e)
		}
		c.mu.Unlock()
		return
	}
	raw = append([]byte(nil), raw...)
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.memory[key]; ok {
		c.memBytes -= int64(len(e.raw))
		e.raw = raw
		e.createdAt = createdAt
		c.memBytes += int64(len(e.raw))
		c.lru.MoveToFront(e.element)
	} else {
		e = &entry{
			key:       key,
			raw:       raw,
			createdAt: createdAt,
		}
		e.element = c.lru.PushFront(e)
		c.memory[key] = e
		c.memBytes += int64(len(e.raw))
	}
	for c.memBytes > c.maxMemBytes && c.lru.Len() > 0 {
		c.removeMemoryLocked(c.lru.Back().Value.(*entry))
	}
}

func (c *Cache) diskGet(key string, ttl time.Duration) ([]byte, time.Time, bool) {
	path := c.diskPath(key)
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return nil, time.Time{}, false
	}
	if ttl > 0 && time.Since(info.ModTime()) > ttl {
		_ = os.Remove(path)
		return nil, time.Time{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, time.Time{}, false
	}
	return raw, info.ModTime(), true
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
	if err := tmp.Close(); err != nil {
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		return
	}
	ok = true
	c.maybeCleanupDisk()
}

// PruneDisk immediately runs disk cache cleanup (removing stale temp files,
// expired entries, and oldest cache files above configured limits).
func (c *Cache) PruneDisk() {
	if c.dir == "" {
		return
	}
	c.pruneMu.Lock()
	defer c.pruneMu.Unlock()
	now := time.Now()
	c.cleanupDiskLocked(now)
	c.lastPrune = now
	c.writesSincePrune = 0
}

func (c *Cache) maybeCleanupDisk() {
	c.pruneMu.Lock()
	defer c.pruneMu.Unlock()
	c.writesSincePrune++
	now := time.Now()
	if c.lastPrune.IsZero() || now.Sub(c.lastPrune) >= c.pruneInterval || c.writesSincePrune >= c.pruneEvery {
		c.cleanupDiskLocked(now)
		c.lastPrune = now
		c.writesSincePrune = 0
	}
}

func (c *Cache) cleanupDiskLocked(now time.Time) {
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
		if de.IsDir() {
			continue
		}
		name := de.Name()
		if strings.HasPrefix(name, ".cache-") {
			if info, err := de.Info(); err == nil && now.Sub(info.ModTime()) > staleTempFileAge {
				_ = os.Remove(filepath.Join(c.dir, name))
			}
			continue
		}
		// Only files this cache wrote may be deleted.
		if !isCacheEntryName(name) {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		path := filepath.Join(c.dir, name)
		if c.defaultTTL > 0 && now.Sub(info.ModTime()) > c.defaultTTL {
			_ = os.Remove(path)
			continue
		}
		files = append(files, fileInfo{path, info.ModTime(), info.Size()})
		total += info.Size()
	}
	slices.SortFunc(files, func(a, b fileInfo) int {
		return a.modTime.Compare(b.modTime)
	})
	for (c.maxFiles >= 0 && len(files) > c.maxFiles) || (c.maxDiskBytes >= 0 && total > c.maxDiskBytes) {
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
	raw, modTime, ok := c.diskGet(key, ttl)
	if !ok {
		return nil, false
	}
	c.memoryPutAt(key, raw, modTime)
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
	raw, modTime, ok := c.diskGet(key, ttl)
	if !ok {
		return "", false
	}
	c.memoryPutAt(key, raw, modTime)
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

	normalReturn := false
	defer func() {
		r := recover()
		if r != nil {
			call.err = fmt.Errorf("singleflight panic: %v", r)
		} else if !normalReturn {
			call.err = errors.New("singleflight aborted")
		}
		c.flightsMu.Lock()
		delete(c.flights, key)
		c.flightsMu.Unlock()
		close(call.done)
		if r != nil {
			panic(r)
		}
	}()

	call.val, call.err = fn()
	normalReturn = true
	return call.val, call.err
}
