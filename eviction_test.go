package zzcache

import (
	"errors"
	"fmt"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewWithOptionsValidation(t *testing.T) {
	_, err := NewWithOptions(Options{Shards: 0})
	assert.ErrorIs(t, err, ErrNoShards)

	_, err = NewWithOptions(Options{Shards: 4, MaxEntries: -1})
	assert.ErrorIs(t, err, ErrInvalidMaxEntries)

	_, err = NewWithOptions(Options{Shards: 4, MaxEntries: 10, EvictionPolicy: "fifo"})
	assert.ErrorIs(t, err, ErrInvalidEvictionPolicy)

	// Zero MaxEntries disables eviction even if a policy is specified.
	c, err := NewWithOptions(Options{Shards: 4, MaxEntries: 0, EvictionPolicy: EvictionLRU})
	require.NoError(t, err)
	for _, s := range c.shards {
		assert.Nil(t, s.evictor)
	}

	// Positive MaxEntries with empty EvictionPolicy defaults to LRU.
	c, err = NewWithOptions(Options{Shards: 1, MaxEntries: 2})
	require.NoError(t, err)
	require.NoError(t, c.Set([]byte("a"), []byte("1"), 0))
	require.NoError(t, c.Set([]byte("b"), []byte("2"), 0))
	_, err = c.Get([]byte("a"))
	require.NoError(t, err)
	require.NoError(t, c.Set([]byte("c"), []byte("3"), 0))
	_, err = c.Get([]byte("b"))
	assert.ErrorIs(t, err, ErrNotFound)
	v, err := c.Get([]byte("a"))
	require.NoError(t, err)
	assert.Equal(t, "1", string(v))
}

func TestEvictionLRU(t *testing.T) {
	for _, storeType := range []string{"", "radix"} {
		t.Run("store="+storeType, func(t *testing.T) {
			c, err := NewWithOptions(Options{
				Shards:         1,
				StoreType:      storeType,
				MaxEntries:     3,
				EvictionPolicy: EvictionLRU,
			})
			require.NoError(t, err)

			require.NoError(t, c.Set([]byte("a"), []byte("1"), 0))
			require.NoError(t, c.Set([]byte("b"), []byte("2"), 0))
			require.NoError(t, c.Set([]byte("c"), []byte("3"), 0))
			assert.Equal(t, 3, c.Count())
			assert.Equal(t, uint64(0), c.Stats().Evictions)

			// Access "a" so "b" becomes least recently used.
			v, err := c.Get([]byte("a"))
			require.NoError(t, err)
			assert.Equal(t, "1", string(v))

			// Updating "b" refreshes its recency without evicting anything.
			require.NoError(t, c.Set([]byte("b"), []byte("22"), 0))
			assert.Equal(t, 3, c.Count())
			assert.Equal(t, uint64(0), c.Stats().Evictions)

			// Inserting "d" must evict "c" (now the least recently used).
			require.NoError(t, c.Set([]byte("d"), []byte("4"), 0))
			assert.Equal(t, 3, c.Count())
			assert.Equal(t, uint64(1), c.Stats().Evictions)

			_, err = c.Get([]byte("c"))
			assert.ErrorIs(t, err, ErrNotFound)

			v, err = c.Get([]byte("b"))
			require.NoError(t, err)
			assert.Equal(t, "22", string(v))

			// Deleting "a" frees a slot so inserting "e" does not evict.
			require.NoError(t, c.Delete([]byte("a")))
			assert.Equal(t, 2, c.Count())
			require.NoError(t, c.Set([]byte("e"), []byte("5"), 0))
			assert.Equal(t, 3, c.Count())
			assert.Equal(t, uint64(1), c.Stats().Evictions)

			// Flush clears both store and evictor state.
			c.Flush()
			assert.Equal(t, 0, c.Count())
			require.NoError(t, c.Set([]byte("x"), []byte("1"), 0))
			require.NoError(t, c.Set([]byte("y"), []byte("2"), 0))
			require.NoError(t, c.Set([]byte("z"), []byte("3"), 0))
			assert.Equal(t, 3, c.Count())
			assert.Equal(t, uint64(1), c.Stats().Evictions)
		})
	}
}

func TestEvictionLFU(t *testing.T) {
	for _, storeType := range []string{"", "radix"} {
		t.Run("store="+storeType, func(t *testing.T) {
			c, err := NewWithOptions(Options{
				Shards:         1,
				StoreType:      storeType,
				MaxEntries:     3,
				EvictionPolicy: EvictionLFU,
			})
			require.NoError(t, err)

			require.NoError(t, c.Set([]byte("a"), []byte("1"), 0))
			require.NoError(t, c.Set([]byte("b"), []byte("2"), 0))
			require.NoError(t, c.Set([]byte("c"), []byte("3"), 0))

			// Bump frequencies: a=3, b=2, c=1.
			_, err = c.Get([]byte("a"))
			require.NoError(t, err)
			_, err = c.Get([]byte("a"))
			require.NoError(t, err)
			_, err = c.Get([]byte("b"))
			require.NoError(t, err)

			// Inserting "d" must evict "c" (lowest frequency = 1).
			require.NoError(t, c.Set([]byte("d"), []byte("4"), 0))
			assert.Equal(t, 3, c.Count())
			assert.Equal(t, uint64(1), c.Stats().Evictions)
			_, err = c.Get([]byte("c"))
			assert.ErrorIs(t, err, ErrNotFound)

			// Now frequencies are: a=3, b=2, d=1.
			// Updating "d" increments its frequency to 2 (more recent than "b" in freq=2 bucket).
			require.NoError(t, c.Set([]byte("d"), []byte("44"), 0))
			assert.Equal(t, uint64(1), c.Stats().Evictions)

			// Inserting "e" must evict "b" (tied at freq=2 with "d", but "b" is LRU).
			require.NoError(t, c.Set([]byte("e"), []byte("5"), 0))
			assert.Equal(t, 3, c.Count())
			assert.Equal(t, uint64(2), c.Stats().Evictions)
			_, err = c.Get([]byte("b"))
			assert.ErrorIs(t, err, ErrNotFound)

			v, err := c.Get([]byte("d"))
			require.NoError(t, err)
			assert.Equal(t, "44", string(v))

			v, err = c.Get([]byte("a"))
			require.NoError(t, err)
			assert.Equal(t, "1", string(v))
		})
	}
}

func TestEvictionSingleEntryCapacity(t *testing.T) {
	for _, policy := range []EvictionPolicy{EvictionLRU, EvictionLFU} {
		t.Run(string(policy), func(t *testing.T) {
			c, err := NewWithOptions(Options{
				Shards:         1,
				MaxEntries:     1,
				EvictionPolicy: policy,
			})
			require.NoError(t, err)

			require.NoError(t, c.Set([]byte("hot"), []byte("1"), 0))
			for i := 0; i < 5; i++ {
				_, err = c.Get([]byte("hot"))
				require.NoError(t, err)
			}

			// Inserting a new key must evict the existing entry rather than itself.
			require.NoError(t, c.Set([]byte("new"), []byte("2"), 0))
			assert.Equal(t, 1, c.Count())
			assert.Equal(t, uint64(1), c.Stats().Evictions)

			_, err = c.Get([]byte("hot"))
			assert.ErrorIs(t, err, ErrNotFound)
			v, err := c.Get([]byte("new"))
			require.NoError(t, err)
			assert.Equal(t, "2", string(v))
		})
	}
}

func TestEvictionTTLInteraction(t *testing.T) {
	for _, policy := range []EvictionPolicy{EvictionLRU, EvictionLFU} {
		t.Run("read-eviction-"+string(policy), func(t *testing.T) {
			c, err := NewWithOptions(Options{
				Shards:         1,
				MaxEntries:     2,
				EvictionPolicy: policy,
			})
			require.NoError(t, err)

			require.NoError(t, c.Set([]byte("short"), []byte("1"), 15*time.Millisecond))
			require.NoError(t, c.Set([]byte("keep"), []byte("2"), time.Hour))

			time.Sleep(30 * time.Millisecond)

			// Reading the expired key removes it from both store and evictor.
			_, err = c.Get([]byte("short"))
			assert.True(t, errors.Is(err, ErrExpired))
			assert.Equal(t, 1, c.Count())

			// Inserting another key uses the freed slot without evicting "keep".
			require.NoError(t, c.Set([]byte("fresh"), []byte("3"), time.Hour))
			assert.Equal(t, 2, c.Count())
			assert.Equal(t, uint64(0), c.Stats().Evictions)

			v, err := c.Get([]byte("keep"))
			require.NoError(t, err)
			assert.Equal(t, "2", string(v))
		})

		t.Run("janitor-"+string(policy), func(t *testing.T) {
			c, err := NewWithOptions(Options{
				Shards:         1,
				MaxEntries:     2,
				EvictionPolicy: policy,
			})
			require.NoError(t, err)

			require.NoError(t, c.Set([]byte("short"), []byte("1"), 15*time.Millisecond))
			require.NoError(t, c.Set([]byte("keep"), []byte("2"), time.Hour))

			stop := c.StartCleanup(5 * time.Millisecond)
			defer stop()

			time.Sleep(50 * time.Millisecond)
			assert.Equal(t, 1, c.Count())

			require.NoError(t, c.Set([]byte("fresh"), []byte("3"), time.Hour))
			assert.Equal(t, 2, c.Count())
			assert.Equal(t, uint64(0), c.Stats().Evictions)
		})
	}
}

func TestEvictionShardDistribution(t *testing.T) {
	// MaxEntries >= Shards: sum of per-shard capacities equals MaxEntries exactly.
	c, err := NewWithOptions(Options{
		Shards:         4,
		MaxEntries:     10,
		EvictionPolicy: EvictionLRU,
	})
	require.NoError(t, err)
	totalCap := 0
	for _, s := range c.shards {
		totalCap += s.maxEntries
	}
	assert.Equal(t, 10, totalCap)

	for i := 0; i < 200; i++ {
		require.NoError(t, c.Set([]byte("k-"+strconv.Itoa(i)), []byte("v"), 0))
	}
	assert.LessOrEqual(t, c.Count(), 10)
	assert.Greater(t, c.Stats().Evictions, uint64(0))

	// 0 < MaxEntries < Shards: each shard gets at least 1 entry so writes succeed immediately.
	c2, err := NewWithOptions(Options{
		Shards:         8,
		MaxEntries:     3,
		EvictionPolicy: EvictionLFU,
	})
	require.NoError(t, err)
	for _, s := range c2.shards {
		assert.Equal(t, 1, s.maxEntries)
	}
	require.NoError(t, c2.Set([]byte("probe"), []byte("ok"), 0))
	v, err := c2.Get([]byte("probe"))
	require.NoError(t, err)
	assert.Equal(t, "ok", string(v))
}

func TestEvictionWithTypedCache(t *testing.T) {
	raw, err := NewWithOptions(Options{
		Shards:         1,
		MaxEntries:     2,
		EvictionPolicy: EvictionLRU,
	})
	require.NoError(t, err)

	tc := NewTyped[string](raw, nil)
	require.NoError(t, tc.Set([]byte("k1"), "v1", 0))
	require.NoError(t, tc.Set([]byte("k2"), "v2", 0))
	_, err = tc.Get([]byte("k1"))
	require.NoError(t, err)
	require.NoError(t, tc.Set([]byte("k3"), "v3", 0))

	_, err = tc.Get([]byte("k2"))
	assert.ErrorIs(t, err, ErrNotFound)
	v, err := tc.Get([]byte("k1"))
	require.NoError(t, err)
	assert.Equal(t, "v1", v)
}

func TestEvictionConcurrent(t *testing.T) {
	for _, policy := range []EvictionPolicy{EvictionLRU, EvictionLFU} {
		t.Run(string(policy), func(t *testing.T) {
			const (
				shards     = 16
				maxEntries = 128
				workers    = 8
				ops        = 500
			)
			c, err := NewWithOptions(Options{
				Shards:         shards,
				MaxEntries:     maxEntries,
				EvictionPolicy: policy,
			})
			require.NoError(t, err)

			var wg sync.WaitGroup
			for w := 0; w < workers; w++ {
				wg.Add(1)
				go func(id int) {
					defer wg.Done()
					for i := 0; i < ops; i++ {
						key := []byte(fmt.Sprintf("k-%d-%d", id%4, i%80))
						switch i % 5 {
						case 0, 1:
							_ = c.Set(key, []byte("value"), time.Second)
						case 2, 3:
							_, _ = c.Get(key)
						case 4:
							_ = c.Delete(key)
						}
						if i%100 == 0 {
							_ = c.Count()
							_ = c.Stats()
						}
					}
				}(w)
			}
			wg.Wait()

			assert.LessOrEqual(t, c.Count(), maxEntries)
			for _, s := range c.shards {
				assert.Equal(t, s.count(), s.evictor.len())
			}
		})
	}
}
