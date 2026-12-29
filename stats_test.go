package zzcache

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStatsCounters(t *testing.T) {
	for _, storeType := range []string{"", "radix"} {
		name := storeType
		if name == "" {
			name = "map"
		}
		t.Run(name, func(t *testing.T) {
			c, err := NewWithOptions(Options{Shards: 4, StoreType: storeType})
			require.NoError(t, err)
			require.NoError(t, c.Set([]byte("a"), []byte("1"), 0))
			require.NoError(t, c.Set([]byte("b"), []byte("2"), 0))
			_, err = c.Get([]byte("a"))
			require.NoError(t, err)
			_, err = c.Get([]byte("missing"))
			assert.True(t, errors.Is(err, ErrNotFound))
			require.NoError(t, c.Delete([]byte("b")))
			// Deleting a missing key is not an error, so it counts as a
			// successful Delete call too.
			require.NoError(t, c.Delete([]byte("missing")))

			st := c.Stats()
			assert.Equal(t, uint64(1), st.Hits)
			assert.Equal(t, uint64(1), st.Misses)
			assert.Equal(t, uint64(0), st.Evictions)
			assert.Equal(t, uint64(2), st.Deletes)
			assert.Equal(t, uint64(0), st.Expirations)
			assert.Equal(t, 1, st.Entries)
			assert.Equal(t, c.Count(), st.Entries)
		})
	}
}

func TestStatsEntriesAfterEviction(t *testing.T) {
	for _, storeType := range []string{"", "radix"} {
		name := storeType
		if name == "" {
			name = "map"
		}
		t.Run(name, func(t *testing.T) {
			c, err := NewWithOptions(Options{Shards: 1, StoreType: storeType, MaxEntries: 2})
			require.NoError(t, err)
			require.NoError(t, c.Set([]byte("a"), []byte("1"), 0))
			require.NoError(t, c.Set([]byte("b"), []byte("2"), 0))
			require.NoError(t, c.Set([]byte("c"), []byte("3"), 0))

			st := c.Stats()
			assert.Equal(t, uint64(1), st.Evictions)
			assert.Equal(t, 2, st.Entries)
		})
	}
}

func TestStatsExpirationsOnRead(t *testing.T) {
	for _, storeType := range []string{"", "radix"} {
		name := storeType
		if name == "" {
			name = "map"
		}
		for _, bounded := range []bool{false, true} {
			label := name + "_unbounded"
			if bounded {
				label = name + "_bounded"
			}
			t.Run(label, func(t *testing.T) {
				opts := Options{Shards: 2, StoreType: storeType}
				if bounded {
					opts.MaxEntries = 8
				}
				c, err := NewWithOptions(opts)
				require.NoError(t, err)
				require.NoError(t, c.Set([]byte("expiring"), []byte("v"), 10*time.Millisecond))
				time.Sleep(50 * time.Millisecond)

				_, err = c.Get([]byte("expiring"))
				require.True(t, errors.Is(err, ErrExpired))
				st := c.Stats()
				assert.Equal(t, uint64(1), st.Expirations)
				assert.Equal(t, uint64(1), st.Misses)
				assert.Equal(t, 0, st.Entries)

				// The entry is gone: the next Get is a plain miss and does
				// not count as another expiration.
				_, err = c.Get([]byte("expiring"))
				require.True(t, errors.Is(err, ErrNotFound))
				st = c.Stats()
				assert.Equal(t, uint64(1), st.Expirations)
				assert.Equal(t, uint64(2), st.Misses)
			})
		}
	}
}

func TestStatsExpirationsFromJanitor(t *testing.T) {
	for _, storeType := range []string{"", "radix"} {
		name := storeType
		if name == "" {
			name = "map"
		}
		t.Run(name, func(t *testing.T) {
			c, err := NewWithOptions(Options{Shards: 2, StoreType: storeType})
			require.NoError(t, err)
			require.NoError(t, c.Set([]byte("a"), []byte("v"), 5*time.Millisecond))
			require.NoError(t, c.Set([]byte("b"), []byte("v"), 5*time.Millisecond))
			require.NoError(t, c.Set([]byte("keep"), []byte("v"), 0))
			time.Sleep(30 * time.Millisecond)

			c.cleanup()

			st := c.Stats()
			assert.Equal(t, uint64(2), st.Expirations)
			assert.Equal(t, 1, st.Entries)
			assert.Equal(t, uint64(0), st.Hits)
			assert.Equal(t, uint64(0), st.Misses)
		})
	}
}

func TestStatsExpirationsCountedOnce(t *testing.T) {
	c, err := New(2, "")
	require.NoError(t, err)
	require.NoError(t, c.Set([]byte("a"), []byte("v"), 5*time.Millisecond))
	time.Sleep(30 * time.Millisecond)

	// Both the janitor and a read see the expired entry; only the eviction
	// that removes it must be counted.
	c.cleanup()
	_, err = c.Get([]byte("a"))
	require.True(t, errors.Is(err, ErrNotFound))
	assert.Equal(t, uint64(1), c.Stats().Expirations)
}

func TestLatencyDisabledByDefault(t *testing.T) {
	for _, storeType := range []string{"", "radix"} {
		name := storeType
		if name == "" {
			name = "map"
		}
		t.Run(name, func(t *testing.T) {
			c, err := New(4, storeType)
			require.NoError(t, err)
			require.NoError(t, c.Set([]byte("k"), []byte("v"), 0))
			_, err = c.Get([]byte("k"))
			require.NoError(t, err)

			st := c.Stats()
			assert.Equal(t, LatencyStats{}, st.GetLatency)
			assert.Equal(t, LatencyStats{}, st.SetLatency)
		})
	}
}

func TestLatencyTracking(t *testing.T) {
	for _, storeType := range []string{"", "radix"} {
		name := storeType
		if name == "" {
			name = "map"
		}
		t.Run(name, func(t *testing.T) {
			c, err := NewWithOptions(Options{Shards: 4, StoreType: storeType, TrackLatency: true})
			require.NoError(t, err)
			require.NoError(t, c.Set([]byte("k"), []byte("v"), 0))
			_, err = c.Get([]byte("k"))
			require.NoError(t, err)
			_, err = c.Get([]byte("missing"))
			require.Error(t, err)

			st := c.Stats()
			assert.Equal(t, uint64(1), st.SetLatency.Samples)
			assert.Equal(t, uint64(2), st.GetLatency.Samples)
			assert.GreaterOrEqual(t, st.GetLatency.P99, st.GetLatency.P95)
			assert.GreaterOrEqual(t, st.GetLatency.P95, st.GetLatency.P50)
			assert.GreaterOrEqual(t, st.GetLatency.P50, time.Duration(0))
			assert.GreaterOrEqual(t, st.SetLatency.P99, st.SetLatency.P95)
			assert.GreaterOrEqual(t, st.SetLatency.P95, st.SetLatency.P50)
		})
	}
}

func TestLatencySampleEvery(t *testing.T) {
	c, err := NewWithOptions(Options{Shards: 1, TrackLatency: true, LatencySampleEvery: 4})
	require.NoError(t, err)
	for i := 0; i < 20; i++ {
		require.NoError(t, c.Set([]byte(fmt.Sprintf("k%d", i)), []byte("v"), 0))
	}
	assert.Equal(t, uint64(5), c.Stats().SetLatency.Samples)
	assert.Equal(t, uint64(0), c.Stats().GetLatency.Samples)

	// Get and Set sample independently.
	for i := 0; i < 8; i++ {
		_, _ = c.Get([]byte("k0"))
	}
	assert.Equal(t, uint64(2), c.Stats().GetLatency.Samples)
}

func TestLatencyRingCapsSamples(t *testing.T) {
	c, err := NewWithOptions(Options{Shards: 1, TrackLatency: true})
	require.NoError(t, err)
	for i := 0; i < 3*latencySamples; i++ {
		require.NoError(t, c.Set([]byte(fmt.Sprintf("k%d", i)), []byte("v"), 0))
	}
	assert.Equal(t, uint64(latencySamples), c.Stats().SetLatency.Samples)
}

func TestLatencyConcurrent(t *testing.T) {
	c, err := NewWithOptions(Options{Shards: 4, TrackLatency: true, LatencySampleEvery: 2})
	require.NoError(t, err)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				key := []byte(fmt.Sprintf("k%d", (g*200+i)%64))
				_ = c.Set(key, []byte("v"), time.Millisecond)
				_, _ = c.Get(key)
				if i%10 == 0 {
					_ = c.Delete(key)
				}
				if i%25 == 0 {
					_ = c.Stats()
				}
			}
		}(g)
	}
	wg.Wait()
	st := c.Stats()
	assert.Greater(t, st.GetLatency.Samples, uint64(0))
	assert.LessOrEqual(t, st.GetLatency.Samples, uint64(4*latencySamples))
	assert.LessOrEqual(t, st.SetLatency.Samples, uint64(4*latencySamples))
}

func TestSummarizeLatency(t *testing.T) {
	assert.Equal(t, LatencyStats{}, summarizeLatency(nil))

	samples := make([]uint64, 100)
	for i := range samples {
		samples[i] = uint64(i + 1)
	}
	got := summarizeLatency(samples)
	assert.Equal(t, uint64(100), got.Samples)
	assert.Equal(t, 50*time.Nanosecond, got.P50)
	assert.Equal(t, 95*time.Nanosecond, got.P95)
	assert.Equal(t, 99*time.Nanosecond, got.P99)

	// A single sample is every percentile.
	one := LatencyStats{Samples: 1, P50: 7 * time.Nanosecond, P95: 7 * time.Nanosecond, P99: 7 * time.Nanosecond}
	assert.Equal(t, one, summarizeLatency([]uint64{7}))

	// Nearest-rank on two unsorted samples: rank 1 is 2, rank 2 is 10.
	two := summarizeLatency([]uint64{10, 2})
	assert.Equal(t, uint64(2), two.Samples)
	assert.Equal(t, 2*time.Nanosecond, two.P50)
	assert.Equal(t, 10*time.Nanosecond, two.P95)
	assert.Equal(t, 10*time.Nanosecond, two.P99)
}

func TestStatsEntriesLifecycle(t *testing.T) {
	for _, storeType := range []string{"", "radix"} {
		name := storeType
		if name == "" {
			name = "map"
		}
		for _, limit := range []int{0, 3} {
			t.Run(fmt.Sprintf("%s/limit=%d", name, limit), func(t *testing.T) {
				c, err := NewWithOptions(Options{Shards: 1, StoreType: storeType, MaxEntries: limit})
				require.NoError(t, err)
				checkEntries := func(want int) {
					t.Helper()
					st := c.Stats()
					assert.Equal(t, want, st.Entries)
					assert.Equal(t, c.Count(), st.Entries)
				}

				require.NoError(t, c.Set([]byte("a"), []byte("1"), 0))
				require.NoError(t, c.Set([]byte("b"), []byte("2"), 0))
				checkEntries(2)

				// Overwriting an existing key must not change the count.
				require.NoError(t, c.Set([]byte("a"), []byte("3"), 0))
				checkEntries(2)

				require.NoError(t, c.Set([]byte("c"), []byte("4"), 0))
				checkEntries(3)
				if limit > 0 {
					require.NoError(t, c.Set([]byte("d"), []byte("5"), 0))
					checkEntries(3)
					assert.Equal(t, uint64(1), c.Stats().Evictions)
				}

				require.NoError(t, c.Delete([]byte("a")))
				checkEntries(2)
				require.NoError(t, c.Delete([]byte("missing")))
				checkEntries(2)

				c.Flush()
				checkEntries(0)

				require.NoError(t, c.Set([]byte("x"), []byte("1"), 0))
				require.NoError(t, c.Set([]byte("y"), []byte("2"), 0))
				checkEntries(2)

				// An expired key stays counted until a read or cleanup
				// removes it.
				setExpired(t, c, "expired")
				checkEntries(3)
				_, err = c.Get([]byte("expired"))
				require.True(t, errors.Is(err, ErrExpired))
				checkEntries(2)
				c.cleanup()
				checkEntries(2)
				assert.Equal(t, uint64(1), c.Expirations())

				require.NoError(t, c.Delete([]byte("y")))
				checkEntries(1)
				c.Flush()
				checkEntries(0)
			})
		}
	}
}

func TestLatencySnapshotAfterFirstRecord(t *testing.T) {
	r := &latencyRing{}
	r.record(17 * time.Nanosecond)
	snapshot := r.snapshot()
	require.Len(t, snapshot, 1)
	assert.Equal(t, uint64(17), snapshot[0])
}

func TestLatencySnapshotConcurrentFirstWrites(t *testing.T) {
	for round := 0; round < 50; round++ {
		r := &latencyRing{}
		var wg sync.WaitGroup
		invalid := make(chan uint64, 1)

		for w := 0; w < 8; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r.record(time.Nanosecond)
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				for _, sample := range r.snapshot() {
					if sample == 0 {
						select {
						case invalid <- sample:
						default:
						}
						return
					}
				}
			}
		}()
		wg.Wait()

		select {
		case sample := <-invalid:
			t.Fatalf("snapshot observed unpublished latency sample: %d", sample)
		default:
		}
	}
}
