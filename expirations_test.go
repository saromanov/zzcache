package zzcache

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Use a timestamp in the past so these tests never have to sleep.
func setExpired(t *testing.T, c *Cache, key string) {
	t.Helper()
	k := []byte(key)
	require.NoError(t, c.Set(k, []byte("value"), 0))
	s := c.shards[c.getShard(k)]
	buf, err := s.store.Get(key)
	require.NoError(t, err)
	binary.BigEndian.PutUint64(buf, 1)
	require.NoError(t, s.store.Set(key, buf))
}

func TestExpirations(t *testing.T) {
	for _, store := range []string{"map", "radix"} {
		for _, limit := range []int{0, 2} {
			t.Run(fmt.Sprintf("%s/limit=%d", store, limit), func(t *testing.T) {
				c, err := NewWithOptions(Options{Shards: 1, StoreType: store, MaxEntries: limit})
				require.NoError(t, err)
				setExpired(t, c, "read")
				setExpired(t, c, "clean")
				assert.Zero(t, c.Expirations())

				_, err = c.Get([]byte("read"))
				assert.ErrorIs(t, err, ErrExpired)
				_, err = c.Get([]byte("read"))
				assert.ErrorIs(t, err, ErrNotFound)
				assert.Equal(t, uint64(1), c.Expirations())
				c.cleanup()
				c.cleanup()
				assert.Equal(t, uint64(2), c.Expirations())
				assert.Equal(t, Stats{Misses: 2, Expirations: 2}, c.Stats())

				setExpired(t, c, "refresh")
				for _, key := range []string{"refresh", "live", "new"} {
					require.NoError(t, c.Set([]byte(key), []byte("fresh"), 0))
				}
				c.cleanup()
				require.NoError(t, c.Delete([]byte("live")))
				c.Flush()
				assert.Equal(t, uint64(2), c.Expirations())
			})
		}
	}
}

func TestExpirationsCountEachRemovalOnce(t *testing.T) {
	c, err := New(4, "radix")
	require.NoError(t, err)
	for i := 0; i < 64; i++ {
		setExpired(t, c, itoa(i))
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		c.cleanup()
	}()
	for i := 0; i < 64; i++ {
		_, _ = c.Get([]byte(itoa(i)))
		assert.LessOrEqual(t, c.Expirations(), uint64(64))
	}
	wg.Wait()
	assert.Equal(t, uint64(64), c.Expirations())
}

type failingDeleteStore struct{ *Map }

func (f failingDeleteStore) Delete(string) error { return errors.New("delete failed") }

func TestExpirationsIgnoreFailedDeletes(t *testing.T) {
	c, err := New(1, "")
	require.NoError(t, err)
	setExpired(t, c, "key")
	s := c.shards[0]
	s.store = failingDeleteStore{s.store.(*Map)}
	_, err = c.Get([]byte("key"))
	assert.ErrorIs(t, err, ErrExpired)
	assert.Zero(t, s.cleanupExpired())
	assert.Zero(t, c.Expirations())
	assert.Equal(t, 1, c.Count())
}
