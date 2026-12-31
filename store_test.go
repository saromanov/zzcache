package zzcache

import (
	"sync"
	"testing"
)

func TestStoreConcurrentAccess(t *testing.T) {
	for name, newStore := range map[string]func() Store{"map": NewMap, "radix": NewRadix} {
		t.Run(name, func(t *testing.T) {
			store := newStore()
			var wg sync.WaitGroup
			for i := 0; i < 4; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for j := 0; j < 100; j++ {
						_ = store.Set("key", []byte("value"))
						_, _ = store.Get("key")
						store.(RangingStore).Range(func(string, []byte) bool { return true })
						_ = store.Delete("key")
					}
				}()
			}
			wg.Wait()
		})
	}
}
