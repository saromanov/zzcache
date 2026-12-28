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
	mu            sync.RWMutex
	store         Store
	maxEntries    int
	evictor       evictor
	hitCount      uint64
	missCount     uint64
	evictionCount uint64
}

// newShard creates a new shard
func newShard(s Store, maxEntries int, policy EvictionPolicy) *shard {
	sh := &shard{
		store:      s,
		maxEntries: maxEntries,
	}
	if maxEntries > 0 {
		sh.evictor = newEvictor(policy, maxEntries)
	}
	return sh
}

// set provides inserting of the data
func (s *shard) set(key, value []byte, d time.Duration) error {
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
	if err := s.store.Set(k, buf); err != nil {
		return err
	}
	if s.evictor != nil {
		if s.evictor.contains(k) {
			s.evictor.touch(k)
		} else {
			for s.evictor.len() >= s.maxEntries {
				victim, ok := s.evictor.evict()
				if !ok {
					break
				}
				_ = s.store.Delete(victim)
				atomic.AddUint64(&s.evictionCount, 1)
			}
			s.evictor.add(k)
		}
	}
	return nil
}

func (s *shard) get(key []byte) ([]byte, error) {
	k := string(key)
	var (
		buf []byte
		err error
	)
	if s.evictor == nil {
		s.mu.RLock()
		buf, err = s.store.Get(k)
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
			// Evict the expired entry so it does not leak memory.
			atomic.AddUint64(&s.missCount, 1)
			s.mu.Lock()
			_ = s.store.Delete(k)
			s.mu.Unlock()
			return nil, ErrExpired
		}
	} else {
		s.mu.Lock()
		buf, err = s.store.Get(k)
		if err != nil {
			s.mu.Unlock()
			atomic.AddUint64(&s.missCount, 1)
			return nil, ErrNotFound
		}
		if len(buf) < ttlHeaderSize {
			s.mu.Unlock()
			atomic.AddUint64(&s.missCount, 1)
			return nil, ErrCorrupted
		}

		ttl := int64(binary.BigEndian.Uint64(buf[:ttlHeaderSize]))
		if ttl != 0 && time.Now().UTC().UnixNano() > ttl {
			_ = s.store.Delete(k)
			s.evictor.remove(k)
			s.mu.Unlock()
			atomic.AddUint64(&s.missCount, 1)
			return nil, ErrExpired
		}
		s.evictor.touch(k)
		s.mu.Unlock()
	}

	// Copy the value out: the returned slice must not alias
	// the stored buffer.
	value := buf[ttlHeaderSize:]
	out := make([]byte, len(value))
	copy(out, value)
	atomic.AddUint64(&s.hitCount, 1)
	return out, nil
}

func (s *shard) del(key []byte) error {
	k := string(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.store.Delete(k)
	if s.evictor != nil {
		s.evictor.remove(k)
	}
	return err
}
