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
	// Hits is the number of Get calls that returned a stored value.
	Hits uint64
	// Misses is the number of Get calls that found no live value.
	Misses uint64
	// Evictions is the number of entries evicted to stay within MaxEntries.
	Evictions uint64
	// Deletes is the number of Delete calls that returned no error.
	// A call for a missing key counts, because deleting a missing key
	// is not an error.
	Deletes uint64
	// Expirations is the number of entries evicted because their TTL elapsed,
	// either on read or by the background janitor.
	Expirations uint64
	// Entries is the number of stored entries at the time of the call;
	// the same value as Count().
	Entries int
	// GetLatency and SetLatency summarize sampled operation latencies.
	// They are zero unless Options.TrackLatency is set.
	GetLatency LatencyStats
	SetLatency LatencyStats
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

// Stats returns a snapshot of the cache statistics: accumulated hits, misses,
// capacity evictions, deletes and expirations, the current entry count, and
// latency percentiles when Options.TrackLatency is enabled.
func (c *Cache) Stats() Stats {
	if c == nil {
		return Stats{}
	}
	var st Stats
	var getSamples, setSamples []uint64
	for _, s := range c.shards {
		st.Hits += s.hits()
		st.Misses += s.misses()
		st.Evictions += s.evictions()
		st.Deletes += s.deletes()
		st.Entries += s.count()
		getSamples = append(getSamples, s.getLatency.snapshot()...)
		setSamples = append(setSamples, s.setLatency.snapshot()...)
	}
	st.Expirations = c.Expirations()
	st.GetLatency = summarizeLatency(getSamples)
	st.SetLatency = summarizeLatency(setSamples)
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
	if _, ok := s.store.(RangingStore); !ok {
		return 0
	}
	return int(s.entryCount.Load())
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
	remaining := 0
	for _, key := range keys {
		if err := s.store.Delete(key); err != nil {
			remaining++
		}
	}
	s.entryCount.Store(int64(remaining))
	if s.lru != nil {
		s.lru.clear()
	}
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

func (s *shard) deletes() uint64 {
	return atomic.LoadUint64(&s.deleteCount)
}
