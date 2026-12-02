// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"sync/atomic"
	"time"
)

// resultCache is a small FIFO cache for successful query responses. Dashboards
// and polling clients repeat identical requests, so this removes most of
// the repeated evaluation work without any cross-request consistency needs.
type resultCache struct {
	mu      sync.Mutex
	entries map[string]*cacheEntry
	order   []string
	max     int
	ttl     time.Duration
	hits    atomic.Uint64
	misses  atomic.Uint64
}

type cacheEntry struct {
	body []byte
	exp  time.Time
}

func newResultCache(max int, ttl time.Duration) *resultCache {
	if max <= 0 {
		max = 1
	}
	return &resultCache{entries: make(map[string]*cacheEntry, max), max: max, ttl: ttl}
}

func cacheKey(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (c *resultCache) get(key string) ([]byte, bool) {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || now.After(e.exp) {
		c.misses.Add(1)
		return nil, false
	}
	c.hits.Add(1)
	return e.body, true
}

func (c *resultCache) set(key string, body []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[key]; exists {
		c.entries[key] = &cacheEntry{body: body, exp: time.Now().Add(c.ttl)}
		return
	}
	if len(c.order) >= c.max {
		oldest := c.order[0]
		c.order = c.order[1:]
		delete(c.entries, oldest)
	}
	c.order = append(c.order, key)
	c.entries[key] = &cacheEntry{body: body, exp: time.Now().Add(c.ttl)}
}

func (c *resultCache) stats() (entries int, hits, misses uint64) {
	c.mu.Lock()
	entries = len(c.entries)
	c.mu.Unlock()
	return entries, c.hits.Load(), c.misses.Load()
}
