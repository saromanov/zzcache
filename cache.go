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

// Options configures a Cache created with NewWithOptions.
type Options struct {
	// Shards is the number of cache shards. Must be > 0.
	Shards uint32
	// StoreType selects the backing store: "" (default map) or "radix".
	StoreType string
	// MaxEntries bounds the total number of entries across all shards.
	// Zero disables capacity-based eviction (unbounded). When positive,
	// capacity is distributed across shards (with a minimum of 1 entry
	// per shard) so each shard enforces its limit independently.
	MaxEntries int
	// EvictionPolicy selects which entry is evicted when a shard is full.
	// Defaults to EvictionLRU when MaxEntries > 0 and EvictionPolicy is empty.
	EvictionPolicy EvictionPolicy
}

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
func NewWithOptions(opts Options) (*Cache, error) {
	if opts.Shards == 0 {
		return nil, ErrNoShards
	}
	if opts.MaxEntries < 0 {
		return nil, ErrInvalidMaxEntries
	}
	policy := opts.EvictionPolicy
	switch policy {
	case EvictionNone, EvictionLRU, EvictionLFU:
	default:
		return nil, ErrInvalidEvictionPolicy
	}
	if opts.MaxEntries > 0 && policy == EvictionNone {
		policy = EvictionLRU
	}

	storeFunc := NewMap
	if opts.StoreType == "radix" {
		storeFunc = NewRadix
	}
	return &Cache{
		hash:   new(CRC32),
		shards: initShards(opts.Shards, storeFunc, opts.MaxEntries, policy),
		size:   opts.Shards,
	}, nil
}

func initShards(size uint32, newStore func() Store, maxEntries int, policy EvictionPolicy) []*shard {
	s := make([]*shard, size)
	base := maxEntries / int(size)
	rem := maxEntries % int(size)
	for i := uint32(0); i < size; i++ {
		shardCap := 0
		if maxEntries > 0 {
			shardCap = base
			if int(i) < rem {
				shardCap++
			}
			if shardCap == 0 {
				shardCap = 1
			}
		}
		s[i] = newShard(newStore(), shardCap, policy)
	}
	return s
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
