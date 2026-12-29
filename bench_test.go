package zzcache

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const benchWorkerKeyRange = 10000

func benchWorkerKey(prefix string, workerID uint64, i int) []byte {
	n := workerID*benchWorkerKeyRange + uint64(i%benchWorkerKeyRange)
	return []byte(prefix + strconv.FormatUint(n, 10))
}

func reportEvictionsPerOp(b *testing.B, c *Cache, before uint64) {
	b.Helper()
	b.StopTimer()
	evictions := c.Stats().Evictions - before
	b.ReportMetric(float64(evictions)/float64(b.N), "evictions/op")
}

func benchKey(i int) []byte {
	return []byte("key-" + strconv.Itoa(i%10000))
}

func benchValue() []byte {
	return make([]byte, 128)
}

func BenchmarkSet(b *testing.B) {
	c, _ := New(512, "")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := c.Set(benchKey(i), benchValue(), time.Hour); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSetParallel(b *testing.B) {
	c, _ := New(512, "")
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			if err := c.Set(benchKey(i), benchValue(), time.Hour); err != nil {
				b.Fatal(err)
			}
			i++
		}
	})
}

func BenchmarkGet(b *testing.B) {
	c, _ := New(512, "")
	for i := 0; i < 10000; i++ {
		if err := c.Set(benchKey(i), benchValue(), time.Hour); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := c.Get(benchKey(i)); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkGetParallel(b *testing.B) {
	c, _ := New(512, "")
	for i := 0; i < 10000; i++ {
		if err := c.Set(benchKey(i), benchValue(), time.Hour); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			if _, err := c.Get(benchKey(i)); err != nil {
				b.Fatal(err)
			}
			i++
		}
	})
}

func BenchmarkSetGetMixed(b *testing.B) {
	c, _ := New(512, "")
	for i := 0; i < 10000; i++ {
		if err := c.Set(benchKey(i), benchValue(), time.Hour); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			if err := c.Set(benchKey(i), benchValue(), time.Hour); err != nil {
				b.Fatal(err)
			}
			if _, err := c.Get(benchKey(i)); err != nil {
				b.Fatal(err)
			}
			i++
		}
	})
}

func BenchmarkDelete(b *testing.B) {
	c, _ := New(512, "")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		key := []byte(fmt.Sprintf("del-%d", i))
		if err := c.Set(key, benchValue(), time.Hour); err != nil {
			b.Fatal(err)
		}
		if err := c.Delete(key); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTypedRoundTrip(b *testing.B) {
	key := []byte("user")
	user := typedUser{"Sam", 23}
	data, err := json.Marshal(user)
	if err != nil {
		b.Fatal(err)
	}
	b.Run("raw", func(b *testing.B) {
		c, _ := New(512, "")
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if err := c.Set(key, data, 0); err != nil {
				b.Fatal(err)
			}
			if _, err := c.Get(key); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("JSON", func(b *testing.B) {
		raw, _ := New(512, "")
		c := NewTyped[typedUser](raw, nil)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if err := c.Set(key, user, 0); err != nil {
				b.Fatal(err)
			}
			if _, err := c.Get(key); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkSetEviction(b *testing.B) {
	c, err := NewWithOptions(Options{
		Shards:         64,
		MaxEntries:     1024,
		EvictionPolicy: EvictionLRU,
	})
	if err != nil {
		b.Fatal(err)
	}
	val := benchValue()
	b.ReportAllocs()
	before := c.Stats().Evictions
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := c.Set(benchKey(i), val, time.Hour); err != nil {
			b.Fatal(err)
		}
	}
	reportEvictionsPerOp(b, c, before)
}

func BenchmarkSetEvictionParallel(b *testing.B) {
	c, err := NewWithOptions(Options{
		Shards:         64,
		MaxEntries:     1024,
		EvictionPolicy: EvictionLRU,
	})
	if err != nil {
		b.Fatal(err)
	}
	val := benchValue()
	var nextWorker uint64
	b.ReportAllocs()
	before := c.Stats().Evictions
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		workerID := atomic.AddUint64(&nextWorker, 1) - 1
		i := 0
		for pb.Next() {
			if err := c.Set(benchWorkerKey("key-", workerID, i), val, time.Hour); err != nil {
				b.Fatal(err)
			}
			i++
		}
	})
	reportEvictionsPerOp(b, c, before)
}

func BenchmarkHotSetLRU(b *testing.B) {
	const hotKeys = 512
	val := benchValue()

	b.Run("seq", func(b *testing.B) {
		c, err := NewWithOptions(Options{
			Shards:         64,
			MaxEntries:     1024,
			EvictionPolicy: EvictionLRU,
		})
		if err != nil {
			b.Fatal(err)
		}
		for i := 0; i < hotKeys; i++ {
			if err := c.Set([]byte("hot-"+strconv.Itoa(i)), val, time.Hour); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportAllocs()
		before := c.Stats().Evictions
		b.ResetTimer()
		coldIdx := 0
		for i := 0; i < b.N; i++ {
			if i%5 == 0 {
				key := benchWorkerKey("cold-", 0, coldIdx)
				coldIdx++
				if err := c.Set(key, val, time.Hour); err != nil {
					b.Fatal(err)
				}
			} else {
				key := []byte("hot-" + strconv.Itoa(i%hotKeys))
				_, _ = c.Get(key)
			}
		}
		reportEvictionsPerOp(b, c, before)
	})

	b.Run("parallel", func(b *testing.B) {
		c, err := NewWithOptions(Options{
			Shards:         64,
			MaxEntries:     1024,
			EvictionPolicy: EvictionLRU,
		})
		if err != nil {
			b.Fatal(err)
		}
		for i := 0; i < hotKeys; i++ {
			if err := c.Set([]byte("hot-"+strconv.Itoa(i)), val, time.Hour); err != nil {
				b.Fatal(err)
			}
		}
		var nextWorker uint64
		b.ReportAllocs()
		before := c.Stats().Evictions
		b.ResetTimer()
		b.RunParallel(func(pb *testing.PB) {
			workerID := atomic.AddUint64(&nextWorker, 1) - 1
			i := 0
			coldIdx := 0
			for pb.Next() {
				if i%5 == 0 {
					key := benchWorkerKey("cold-", workerID, coldIdx)
					coldIdx++
					if err := c.Set(key, val, time.Hour); err != nil {
						b.Fatal(err)
					}
				} else {
					key := []byte("hot-" + strconv.Itoa(i%hotKeys))
					_, _ = c.Get(key)
				}
				i++
			}
		})
		reportEvictionsPerOp(b, c, before)
	})
}

var benchHashSink uint32

func BenchmarkHasher(b *testing.B) {
	hashers := []struct {
		name   string
		hasher Hasher
	}{
		{"CRC32", new(CRC32)},
		{"MapHash", NewMapHash()},
	}
	keySets := []struct {
		name string
		keys [][]byte
	}{
		{"16B", makeBenchKeys(1024, "key-0000000-")},
		{"64B", makeBenchKeys(1024, "service:prod:us-east-1:cache:user:session:token:v2:00000000:")},
		{"256B", makeBenchKeys(1024, strings.Repeat("k", 252))},
	}

	for _, ks := range keySets {
		for _, hc := range hashers {
			b.Run(ks.name+"/"+hc.name, func(b *testing.B) {
				b.ReportAllocs()
				var h uint32
				n := len(ks.keys)
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					h = hc.hasher.Do(ks.keys[i%n])
				}
				benchHashSink = h
			})
		}
	}
}

func makeBenchKeys(n int, prefix string) [][]byte {
	keys := make([][]byte, n)
	for i := 0; i < n; i++ {
		keys[i] = []byte(prefix + strconv.Itoa(i))
	}
	return keys
}

func BenchmarkHasherCache(b *testing.B) {
	hashers := []struct {
		name string
		make func() Hasher
	}{
		{"CRC32", func() Hasher { return new(CRC32) }},
		{"MapHash", func() Hasher { return NewMapHash() }},
	}
	keys := makeBenchKeys(10000, "service:prod:us-east-1:cache:user:session:token:v2:")
	val := benchValue()

	for _, hc := range hashers {
		b.Run("Set/"+hc.name, func(b *testing.B) {
			c, err := NewWithOptions(Options{
				Shards: 512,
				Hasher: hc.make(),
			})
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := c.Set(keys[i%len(keys)], val, time.Hour); err != nil {
					b.Fatal(err)
				}
			}
		})

		b.Run("Get/"+hc.name, func(b *testing.B) {
			c, err := NewWithOptions(Options{
				Shards: 512,
				Hasher: hc.make(),
			})
			if err != nil {
				b.Fatal(err)
			}
			for _, k := range keys {
				if err := c.Set(k, val, time.Hour); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := c.Get(keys[i%len(keys)]); err != nil {
					b.Fatal(err)
				}
			}
		})

		b.Run("GetParallel/"+hc.name, func(b *testing.B) {
			c, err := NewWithOptions(Options{
				Shards: 512,
				Hasher: hc.make(),
			})
			if err != nil {
				b.Fatal(err)
			}
			for _, k := range keys {
				if err := c.Set(k, val, time.Hour); err != nil {
					b.Fatal(err)
				}
			}
			var nextWorker uint64
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				workerID := atomic.AddUint64(&nextWorker, 1) - 1
				i := int(workerID*997) % len(keys)
				for pb.Next() {
					if _, err := c.Get(keys[i%len(keys)]); err != nil {
						b.Fatal(err)
					}
					i++
				}
			})
		})
	}
}
