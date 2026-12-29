package zzcache

import (
	"errors"
	"time"
)

// Sentinel errors returned by the cache. Use errors.Is to check for them.
var (
	ErrNotInitialized        = errors.New("cache is not initialized")
	ErrNotFound              = errors.New("element is not found")
	ErrExpired               = errors.New("data has expired")
	ErrNoKey                 = errors.New("key is not defined")
	ErrNoValue               = errors.New("value is not defined")
	ErrKeyTooLarge           = errors.New("key is too large")
	ErrNoShards              = errors.New("number of shards is not defined")
	ErrCorrupted             = errors.New("stored entry is corrupted")
	ErrInvalidMaxEntries     = errors.New("max entries must be non-negative")
	ErrInvalidEvictionPolicy = errors.New("unsupported eviction policy")
)

// Cache defines app objects
type Cache struct {
	hash   Hasher
	shards []*shard
	size   uint32
}

// New creates app. If d passed to Set is zero, the entry never expires.
// Each shard owns its own Store instance, so no store instance
// is shared between shards.
func New(size uint32, storeType string) (*Cache, error) {
	return NewWithOptions(Options{
		Shards:    size,
		StoreType: storeType,
	})
}

// NewWithOptions creates a Cache configured with opts.
// MaxEntries: 0 disables capacity-based eviction. When MaxEntries is greater
// than zero, entries are bounded across shards using opts.EvictionPolicy
// (EvictionDefault selects EvictionLRU). When opts.Hasher is nil, CRC32 is
// used by default.
func NewWithOptions(opts Options) (*Cache, error) {
	if opts.Shards == 0 {
		return nil, ErrNoShards
	}
	if opts.MaxEntries < 0 {
		return nil, ErrInvalidMaxEntries
	}
	switch opts.EvictionPolicy {
	case EvictionDefault, EvictionLRU:
	default:
		return nil, ErrInvalidEvictionPolicy
	}

	storeFunc := NewMap
	if opts.StoreType == "radix" {
		storeFunc = NewRadix
	}

	hasher := opts.Hasher
	if hasher == nil {
		hasher = new(CRC32)
	}

	shardCount := opts.Shards
	if opts.MaxEntries > 0 && int(shardCount) > opts.MaxEntries {
		shardCount = uint32(opts.MaxEntries)
	}

	shards := make([]*shard, shardCount)
	base := 0
	rem := 0
	if opts.MaxEntries > 0 {
		base = opts.MaxEntries / int(shardCount)
		rem = opts.MaxEntries % int(shardCount)
	}
	for i := uint32(0); i < shardCount; i++ {
		capacity := base
		if int(i) < rem {
			capacity++
		}
		sh := newShard(storeFunc(), capacity)
		if opts.TrackLatency {
			sh.getLatency = newLatencyRing(opts.LatencySampleEvery)
			sh.setLatency = newLatencyRing(opts.LatencySampleEvery)
		}
		shards[i] = sh
	}

	return &Cache{
		hash:   hasher,
		shards: shards,
		size:   shardCount,
	}, nil
}

// Set provides inserting to the cache. A zero duration means no expiration.
func (c *Cache) Set(key, value []byte, d time.Duration) error {
	if c == nil {
		return ErrNotInitialized
	}
	if err := validateSet(key, value); err != nil {
		return err
	}
	return c.shards[c.getShard(key)].set(key, value, d)
}

// Get provides getting data from the cache
func (c *Cache) Get(key []byte) ([]byte, error) {
	if c == nil {
		return nil, ErrNotInitialized
	}
	return c.shards[c.getShard(key)].get(key)
}

// Delete provides deleting data from the cache.
// Deleting a missing key is not an error.
func (c *Cache) Delete(key []byte) error {
	if c == nil {
		return ErrNotInitialized
	}
	return c.shards[c.getShard(key)].del(key)
}

func (c *Cache) getShard(key []byte) uint32 {
	hash := c.hash.Do(key)
	return hash % c.size
}

// validateSet provides validating of the input data
// before inserting to the cache
func validateSet(key, value []byte) error {
	if len(key) == 0 {
		return ErrNoKey
	}

	if len(value) == 0 {
		return ErrNoValue
	}

	return nil
}
