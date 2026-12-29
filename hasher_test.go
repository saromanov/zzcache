package zzcache

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type countingHasher struct {
	inner Hasher
	calls uint64
}

func (h *countingHasher) Do(b []byte) uint32 {
	atomic.AddUint64(&h.calls, 1)
	return h.inner.Do(b)
}

func TestCRC32(t *testing.T) {
	h := new(CRC32)
	k := []byte("hello")
	assert.Equal(t, h.Do(k), h.Do(k))
	assert.Equal(t, h.Do(nil), h.Do([]byte{}))
	assert.NotEqual(t, h.Do([]byte("hello")), h.Do([]byte("world")))
}

func TestMapHash(t *testing.T) {
	h := NewMapHash()
	k := []byte("hello")
	assert.Equal(t, h.Do(k), h.Do(k))
	assert.Equal(t, h.Do(nil), h.Do([]byte{}))
	assert.NotEqual(t, h.Do([]byte("hello")), h.Do([]byte("world")))

	// Zero-value and nil receivers fall back to the shared process seed without panicking.
	var zero MapHash
	assert.Equal(t, zero.Do(k), zero.Do(k))
	var nilHasher *MapHash
	assert.Equal(t, zero.Do(k), nilHasher.Do(k))

	// Distinct instances use independent random seeds.
	other := NewMapHash()
	differ := false
	for i := 0; i < 16; i++ {
		sample := []byte("key-" + strconv.Itoa(i))
		if h.Do(sample) != other.Do(sample) {
			differ = true
			break
		}
	}
	assert.True(t, differ, "independent MapHash instances should use different seeds")
}

func TestMapHashConcurrent(t *testing.T) {
	h := NewMapHash()
	key := []byte("concurrent-key")
	want := h.Do(key)

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				assert.Equal(t, want, h.Do(key))
				_ = h.Do([]byte("k-" + strconv.Itoa(id) + "-" + strconv.Itoa(i)))
			}
		}(g)
	}
	wg.Wait()
}

func TestNewWithOptionsHasher(t *testing.T) {
	for _, storeType := range []string{"", "radix"} {
		storeName := storeType
		if storeName == "" {
			storeName = "map"
		}

		t.Run("default_crc32_"+storeName, func(t *testing.T) {
			c, err := NewWithOptions(Options{
				Shards:    8,
				StoreType: storeType,
			})
			require.NoError(t, err)
			_, ok := c.hash.(*CRC32)
			assert.True(t, ok, "default hasher must remain *CRC32")
		})

		t.Run("maphash_"+storeName, func(t *testing.T) {
			c, err := NewWithOptions(Options{
				Shards:    16,
				StoreType: storeType,
				Hasher:    NewMapHash(),
			})
			require.NoError(t, err)

			for i := 0; i < 100; i++ {
				k := []byte("user:" + strconv.Itoa(i))
				v := []byte("val-" + strconv.Itoa(i))
				require.NoError(t, c.Set(k, v, time.Minute))
			}
			assert.Equal(t, 100, c.Count())
			assert.Len(t, c.KeysPrefix([]byte("user:")), 100)

			for i := 0; i < 100; i++ {
				k := []byte("user:" + strconv.Itoa(i))
				got, err := c.Get(k)
				require.NoError(t, err)
				assert.Equal(t, "val-"+strconv.Itoa(i), string(got))
			}

			require.NoError(t, c.Delete([]byte("user:0")))
			_, err = c.Get([]byte("user:0"))
			assert.ErrorIs(t, err, ErrNotFound)
			assert.Equal(t, 99, c.Count())

			c.Flush()
			assert.Equal(t, 0, c.Count())
		})

		t.Run("maphash_bounded_lru_and_typed_"+storeName, func(t *testing.T) {
			c, err := NewWithOptions(Options{
				Shards:         8,
				StoreType:      storeType,
				MaxEntries:     32,
				EvictionPolicy: EvictionLRU,
				Hasher:         NewMapHash(),
			})
			require.NoError(t, err)

			typed := NewTyped[typedUser](c, nil)
			for i := 0; i < 64; i++ {
				k := []byte("u:" + strconv.Itoa(i))
				require.NoError(t, typed.Set(k, typedUser{Name: "n", Age: i}, time.Minute))
			}
			assert.LessOrEqual(t, c.Count(), 32)
			assert.Greater(t, c.Stats().Evictions, uint64(0))
		})

		t.Run("custom_hasher_"+storeName, func(t *testing.T) {
			spy := &countingHasher{inner: fakeHasher{v: 3}}
			c, err := NewWithOptions(Options{
				Shards:    8,
				StoreType: storeType,
				Hasher:    spy,
			})
			require.NoError(t, err)

			key := []byte("routed-key")
			require.NoError(t, c.Set(key, []byte("value"), time.Minute))
			got, err := c.Get(key)
			require.NoError(t, err)
			assert.Equal(t, "value", string(got))

			// Entry must land on shard 3 % 8 = 3.
			assert.Equal(t, 1, c.shards[3].count())
			assert.Equal(t, uint64(2), atomic.LoadUint64(&spy.calls))

			require.NoError(t, c.Delete(key))
			assert.Equal(t, uint64(3), atomic.LoadUint64(&spy.calls))
			assert.Equal(t, 0, c.shards[3].count())
		})

		t.Run("maphash_concurrent_"+storeName, func(t *testing.T) {
			c, err := NewWithOptions(Options{
				Shards:    32,
				StoreType: storeType,
				Hasher:    NewMapHash(),
			})
			require.NoError(t, err)

			var wg sync.WaitGroup
			for g := 0; g < 8; g++ {
				wg.Add(1)
				go func(id int) {
					defer wg.Done()
					for i := 0; i < 200; i++ {
						k := []byte("w-" + strconv.Itoa(id) + "-" + strconv.Itoa(i))
						v := []byte("v-" + strconv.Itoa(i))
						assert.NoError(t, c.Set(k, v, time.Minute))
						got, getErr := c.Get(k)
						assert.NoError(t, getErr)
						assert.Equal(t, v, got)
						if i%3 == 0 {
							assert.NoError(t, c.Delete(k))
						}
					}
				}(g)
			}
			wg.Wait()
		})
	}
}

func TestMapHashDistribution(t *testing.T) {
	const (
		shards = 64
		keys   = 10000
	)
	h := NewMapHash()
	counts := make([]int, shards)
	for i := 0; i < keys; i++ {
		idx := h.Do([]byte("key-"+strconv.Itoa(i))) % shards
		counts[idx]++
	}

	mean := float64(keys) / float64(shards)
	minBound := int(mean * 0.4)
	maxBound := int(mean * 1.6)
	for i, n := range counts {
		assert.GreaterOrEqual(t, n, minBound, "shard %d underloaded (%d < %d)", i, n, minBound)
		assert.LessOrEqual(t, n, maxBound, "shard %d overloaded (%d > %d)", i, n, maxBound)
	}
}
