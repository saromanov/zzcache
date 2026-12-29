package zzcache

import (
	"encoding/binary"
	"sync"
	"sync/atomic"
	"time"
)

const maxKeySize = 65535

// ttlHeaderSize is the size of the 8-byte big-endian TTL header
// stored in front of every value.
const ttlHeaderSize = 8

// shard provides implementation of the shard for cache.
// Each shard has its own lock, so operations on different shards
// do not contend with each other.
type shard struct {
	mu          sync.RWMutex
	store       Store
	lru         *lruPolicy
	hitCount    uint64
	missCount   uint64
	evictCount  uint64
	deleteCount uint64
	expireCount atomic.Uint64
	entryCount  atomic.Int64
	// getLatency and setLatency are nil unless Options.TrackLatency is set.
	getLatency *latencyRing
	setLatency *latencyRing
}

// newShard creates a new shard. A maxEntries value > 0 enables per-shard LRU eviction.
func newShard(s Store, maxEntries int) *shard {
	sh := &shard{
		store: s,
	}
	if maxEntries > 0 {
		sh.lru = newLRUPolicy(maxEntries)
	}
	return sh
}

// set provides inserting of the data
func (s *shard) set(key, value []byte, d time.Duration) error {
	if s.setLatency.enabled() {
		start := time.Now()
		defer func() { s.setLatency.record(time.Since(start)) }()
	}
	if len(key) > maxKeySize {
		return ErrKeyTooLarge
	}

	// A zero duration means no expiration: the TTL header is zero.
	var ttl int64
	if d > 0 {
		ttl = time.Now().UTC().Add(d).UnixNano()
	}

	// buf is a fresh allocation, so the stored value does not alias
	// the caller's slice.
	buf := make([]byte, ttlHeaderSize+len(value))
	binary.BigEndian.PutUint64(buf[:ttlHeaderSize], uint64(ttl))
	copy(buf[ttlHeaderSize:], value)

	k := string(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	_, getErr := s.store.Get(k)
	existed := getErr == nil
	if err := s.store.Set(k, buf); err != nil {
		return err
	}
	if !existed {
		s.entryCount.Add(1)
	}
	if s.lru == nil {
		return nil
	}

	if s.lru.contains(k) {
		s.lru.touch(k)
	} else if evicted, ok := s.lru.add(k); ok {
		if err := s.store.Delete(evicted); err == nil {
			s.entryCount.Add(-1)
		}
		atomic.AddUint64(&s.evictCount, 1)
	}
	return nil
}

func (s *shard) get(key []byte) ([]byte, error) {
	if s.getLatency.enabled() {
		start := time.Now()
		defer func() { s.getLatency.record(time.Since(start)) }()
	}
	k := string(key)
	if s.lru != nil {
		return s.getBounded(k)
	}

	s.mu.RLock()
	buf, err := s.store.Get(k)
	s.mu.RUnlock()
	if err != nil {
		atomic.AddUint64(&s.missCount, 1)
		return nil, ErrNotFound
	}
	if len(buf) < ttlHeaderSize {
		atomic.AddUint64(&s.missCount, 1)
		return nil, ErrCorrupted
	}

	ttl := int64(binary.BigEndian.Uint64(buf[:ttlHeaderSize]))
	// A zero TTL means the entry never expires.
	if ttl != 0 && time.Now().UTC().UnixNano() > ttl {
		// Evict the expired entry after re-checking under the write lock so a
		// concurrent fresh Set for the same key is preserved.
		atomic.AddUint64(&s.missCount, 1)
		s.mu.Lock()
		if cur, getErr := s.store.Get(k); getErr == nil && len(cur) >= ttlHeaderSize {
			curTTL := int64(binary.BigEndian.Uint64(cur[:ttlHeaderSize]))
			if curTTL != 0 && time.Now().UTC().UnixNano() > curTTL {
				s.removeExpired(k)
			}
		}
		s.mu.Unlock()
		return nil, ErrExpired
	}

	// Copy the value out: the returned slice must not alias
	// the stored buffer.
	value := buf[ttlHeaderSize:]
	out := make([]byte, len(value))
	copy(out, value)
	atomic.AddUint64(&s.hitCount, 1)
	return out, nil
}

func (s *shard) getBounded(k string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	buf, err := s.store.Get(k)
	if err != nil {
		atomic.AddUint64(&s.missCount, 1)
		return nil, ErrNotFound
	}
	if len(buf) < ttlHeaderSize {
		atomic.AddUint64(&s.missCount, 1)
		return nil, ErrCorrupted
	}

	ttl := int64(binary.BigEndian.Uint64(buf[:ttlHeaderSize]))
	if ttl != 0 && time.Now().UTC().UnixNano() > ttl {
		atomic.AddUint64(&s.missCount, 1)
		s.removeExpired(k)
		return nil, ErrExpired
	}

	s.lru.touch(k)
	value := buf[ttlHeaderSize:]
	out := make([]byte, len(value))
	copy(out, value)
	atomic.AddUint64(&s.hitCount, 1)
	return out, nil
}

// removeExpired is called under the write lock after checking the current TTL.
func (s *shard) removeExpired(key string) bool {
	if err := s.store.Delete(key); err != nil {
		return false
	}
	if s.lru != nil {
		s.lru.remove(key)
	}
	s.expireCount.Add(1)
	s.entryCount.Add(-1)
	return true
}

func (s *shard) del(key []byte) error {
	k := string(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	_, getErr := s.store.Get(k)
	existed := getErr == nil
	err := s.store.Delete(k)
	if err == nil {
		atomic.AddUint64(&s.deleteCount, 1)
		if existed {
			s.entryCount.Add(-1)
		}
		if s.lru != nil {
			s.lru.remove(k)
		}
	}
	return err
}
