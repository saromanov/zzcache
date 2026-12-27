package zzcache

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type typedUser struct {
	Name string
	Age  int
}

type integerCodec struct{}

func (integerCodec) Encode(n int) ([]byte, error) {
	if n < 0 {
		return nil, strconv.ErrRange
	}
	return []byte(strconv.Itoa(n)), nil
}

func (integerCodec) Decode(data []byte) (int, error) {
	return strconv.Atoi(string(data))
}

func TestTypedCache(t *testing.T) {
	for _, store := range []string{"map", "radix"} {
		t.Run(store, func(t *testing.T) {
			raw, err := New(4, store)
			require.NoError(t, err)
			key := []byte("user")
			c := NewTyped[typedUser](raw, nil)
			want := typedUser{"Sam", 23}
			require.ErrorIs(t, c.Set(nil, want, 0), ErrNoKey)
			require.NoError(t, c.Set(key, want, 0))
			got, err := c.Get(key)
			require.NoError(t, err)
			require.Equal(t, want, got)
			data, err := raw.Get(key)
			require.NoError(t, err)
			require.JSONEq(t, `{"Name":"Sam","Age":23}`, string(data))
			require.NoError(t, c.Delete(key))
			_, err = c.Get(key)
			require.ErrorIs(t, err, ErrNotFound)

			require.NoError(t, c.Set(key, want, time.Nanosecond))
			time.Sleep(time.Millisecond)
			_, err = c.Get(key)
			require.ErrorIs(t, err, ErrExpired)

			// JSON can populate Name before failing to decode Age.
			require.NoError(t, raw.Set(key, []byte(`{"Name":"Sam","Age":false}`), 0))
			got, err = c.Get(key)
			require.Zero(t, got)
			require.ErrorIs(t, err, ErrCorrupted)
			var typeErr *json.UnmarshalTypeError
			require.ErrorAs(t, err, &typeErr)

			ints := NewTyped[int](raw, integerCodec{})
			require.NoError(t, ints.Set(key, 42, time.Minute))
			require.ErrorIs(t, ints.Set(key, -1, 0), strconv.ErrRange)
			n, err := ints.Get(key)
			require.NoError(t, err)
			require.Equal(t, 42, n)
			require.NoError(t, raw.Set(key, []byte("invalid"), 0))
			_, err = ints.Get(key)
			require.ErrorIs(t, err, ErrCorrupted)
			require.ErrorIs(t, err, strconv.ErrSyntax)
		})
	}
}

func TestTypedCacheUninitialized(t *testing.T) {
	for _, c := range []*TypedCache[int]{nil, {}, NewTyped[int](nil, nil)} {
		require.ErrorIs(t, c.Set(nil, 0, 0), ErrNotInitialized)
		_, err := c.Get(nil)
		require.ErrorIs(t, err, ErrNotInitialized)
		require.ErrorIs(t, c.Delete(nil), ErrNotInitialized)
	}
}
