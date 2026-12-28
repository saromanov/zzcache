package zzcache

import (
	"encoding/json"
	"fmt"
	"strconv"
	"testing"
	"time"
)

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

func BenchmarkEvictionLRUHotSet(b *testing.B) {
	benchmarkEvictionHotSet(b, EvictionLRU)
}

func BenchmarkEvictionLFUHotSet(b *testing.B) {
	benchmarkEvictionHotSet(b, EvictionLFU)
}

func benchmarkEvictionHotSet(b *testing.B, policy EvictionPolicy) {
	const (
		shards     = 64
		maxEntries = 1024
		keySpace   = 4096 // 4x capacity so eviction runs continuously
		hotKeys    = 256
	)
	c, err := NewWithOptions(Options{
		Shards:         shards,
		MaxEntries:     maxEntries,
		EvictionPolicy: policy,
	})
	if err != nil {
		b.Fatal(err)
	}
	val := benchValue()
	keys := make([][]byte, keySpace)
	for i := 0; i < keySpace; i++ {
		keys[i] = []byte("evict-" + strconv.Itoa(i))
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		// 75% hot-set reads, 25% writes across the larger key space.
		if i%4 == 0 {
			if err := c.Set(keys[i%keySpace], val, time.Hour); err != nil {
				b.Fatal(err)
			}
		} else {
			_, _ = c.Get(keys[i%hotKeys])
		}
	}
}

func BenchmarkEvictionLRUParallel(b *testing.B) {
	benchmarkEvictionParallel(b, EvictionLRU)
}

func BenchmarkEvictionLFUParallel(b *testing.B) {
	benchmarkEvictionParallel(b, EvictionLFU)
}

func benchmarkEvictionParallel(b *testing.B, policy EvictionPolicy) {
	const (
		shards     = 64
		maxEntries = 2048
		keySpace   = 8192
	)
	c, err := NewWithOptions(Options{
		Shards:         shards,
		MaxEntries:     maxEntries,
		EvictionPolicy: policy,
	})
	if err != nil {
		b.Fatal(err)
	}
	val := benchValue()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			key := []byte("pev-" + strconv.Itoa(i%keySpace))
			if i%2 == 0 {
				if err := c.Set(key, val, time.Hour); err != nil {
					b.Fatal(err)
				}
			} else {
				_, _ = c.Get(key)
			}
			i++
		}
	})
}
