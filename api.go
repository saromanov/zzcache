package zzcache

import (
	"encoding/binary"
	"strings"
	"sync/atomic"
	"time"
)

// RangingStore provides iteration over stored entries.
// Stock stores implement it; a custom store without Range
// supports Count, Keys, KeysPrefix, Flush and the cleanup janitor as no-ops.
type RangingStore interface {
	// Range calls fn for each stored entry until fn returns false.
	// fn must not modify the store.
	Range(fn func(key string, value []byte) bool)
}

// PrefixingStore optionally provides efficient prefix iteration.
type PrefixingStore interface {
	RangingStore
	// RangePrefix follows the Range contract for keys starting with prefix.
	RangePrefix(prefix string, fn func(key string, value []byte) bool)
}

// Stats provides the accumulated cache statistics.
type Stats struct {
	Hits      uint64
	Misses    uint64
	Evictions uint64
}

// Count returns the number of stored entries, including expired
// entries that were not evicted yet.
// Returns 0 for stores that do not support iteration.
func (c *Cache) Count() int {
	if c == nil {
		return 0
	}
	n := 0
	for _, s := range c.shards {
		n += s.count()
	}
	return n
}

// Keys returns the stored keys. The order is not defined.
// Expired entries that were not evicted yet are included.
// Returns nil for stores that do not support iteration.
func (c *Cache) Keys() [][]byte {
	return c.KeysPrefix(nil)
}

// KeysPrefix returns stored keys starting with prefix in no defined order.
// Like Keys, it includes expired entries until eviction. An empty prefix
// matches every key. Radix walks matching subtrees in each shard, while
// the map and other RangingStores without RangePrefix require a full scan.
// Returns nil for stores that do not support iteration.
func (c *Cache) KeysPrefix(prefix []byte) [][]byte {
	if c == nil {
		return nil
	}
	p := string(prefix)
	var out [][]byte
	for _, s := range c.shards {
		out = append(out, s.keys(p)...)
	}
	return out
}

// Flush removes all stored entries.
// No-op for stores that do not support iteration.
func (c *Cache) Flush() {
	if c == nil {
		return
	}
	for _, s := range c.shards {
		s.flush()
	}
}

// DeletePrefix removes stored entries whose keys start with prefix and returns
// the number successfully deleted. An empty prefix matches every key. Expired
// entries are included. Each shard is processed separately, so concurrent
// operations may observe a partially completed deletion. Stores without Range
// are skipped; stores without RangePrefix require a full scan.
func (c *Cache) DeletePrefix(prefix []byte) int {
	if c == nil {
		return 0
	}
	n := 0
	for _, s := range c.shards {
		n += s.deletePrefix(string(prefix))
	}
	return n
}

// Stats returns the accumulated hits, misses, and capacity evictions.
func (c *Cache) Stats() Stats {
	if c == nil {
		return Stats{}
	}
	var st Stats
	for _, s := range c.shards {
		st.Hits += s.hits()
		st.Misses += s.misses()
		st.Evictions += s.evictions()
	}
	return st
}

// Expirations returns the number of entries removed by Get or background
// cleanup because their TTL elapsed. Entries still awaiting removal, manual
// deletions and capacity evictions do not count.
func (c *Cache) Expirations() uint64 {
	if c == nil {
		return 0
	}
	var n uint64
	for _, s := range c.shards {
		n += s.expireCount.Load()
	}
	return n
}

// StartCleanup starts a background goroutine that periodically
// evicts expired entries. Returns a stop function that terminates
// the goroutine. Calling it more than once is not supported.
func (c *Cache) StartCleanup(interval time.Duration) (stop func()) {
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				c.cleanup()
			case <-done:
				return
			}
		}
	}()
	return func() { close(done) }
}

func (c *Cache) cleanup() {
	for _, s := range c.shards {
		s.cleanupExpired()
	}
}

func (s *shard) count() int {
	rs, ok := s.store.(RangingStore)
	if !ok {
		return 0
	}
	n := 0
	s.mu.RLock()
	rs.Range(func(key string, value []byte) bool {
		n++
		return true
	})
	s.mu.RUnlock()
	return n
}

func (s *shard) keys(prefix string) [][]byte {
	rs, ok := s.store.(RangingStore)
	if !ok {
		return nil
	}
	var out [][]byte
	collect := func(key string, _ []byte) bool {
		out = append(out, []byte(key))
		return true
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if prefix == "" {
		rs.Range(collect)
	} else if ps, ok := rs.(PrefixingStore); ok {
		ps.RangePrefix(prefix, collect)
	} else {
		rs.Range(func(key string, value []byte) bool {
			if strings.HasPrefix(key, prefix) {
				return collect(key, value)
			}
			return true
		})
	}
	return out
}

func (s *shard) flush() {
	rs, ok := s.store.(RangingStore)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, 16)
	rs.Range(func(key string, value []byte) bool {
		keys = append(keys, key)
		return true
	})
	for _, key := range keys {
		_ = s.store.Delete(key)
	}
	if s.lru != nil {
		s.lru.clear()
	}
}

func (s *shard) deletePrefix(prefix string) int {
	rs, ok := s.store.(RangingStore)
	if !ok {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var keys []string
	collect := func(key string, _ []byte) bool {
		keys = append(keys, key)
		return true
	}
	if prefix == "" {
		rs.Range(collect)
	} else if ps, ok := rs.(PrefixingStore); ok {
		ps.RangePrefix(prefix, collect)
	} else {
		rs.Range(func(key string, value []byte) bool {
			if strings.HasPrefix(key, prefix) {
				return collect(key, value)
			}
			return true
		})
	}
	removed := 0
	for _, key := range keys {
		if s.store.Delete(key) == nil {
			if s.lru != nil {
				s.lru.remove(key)
			}
			removed++
		}
	}
	return removed
}

func (s *shard) cleanupExpired() int {
	rs, ok := s.store.(RangingStore)
	if !ok {
		return 0
	}
	now := time.Now().UTC().UnixNano()
	expired := make([]string, 0)
	s.mu.RLock()
	rs.Range(func(key string, value []byte) bool {
		if len(value) >= ttlHeaderSize {
			ttl := int64(binary.BigEndian.Uint64(value[:ttlHeaderSize]))
			if ttl != 0 && now > ttl {
				expired = append(expired, key)
			}
		}
		return true
	})
	s.mu.RUnlock()
	removed := 0
	for _, key := range expired {
		s.mu.Lock()
		if cur, err := s.store.Get(key); err == nil && len(cur) >= ttlHeaderSize {
			ttl := int64(binary.BigEndian.Uint64(cur[:ttlHeaderSize]))
			if ttl != 0 && time.Now().UTC().UnixNano() > ttl && s.removeExpired(key) {
				removed++
			}
		}
		s.mu.Unlock()
	}
	return removed
}

func (s *shard) hits() uint64 {
	return atomic.LoadUint64(&s.hitCount)
}

func (s *shard) misses() uint64 {
	return atomic.LoadUint64(&s.missCount)
}

func (s *shard) evictions() uint64 {
	return atomic.LoadUint64(&s.evictCount)
}
