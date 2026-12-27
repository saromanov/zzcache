package zzcache

import (
	"encoding/json"
	"fmt"
	"time"
)

// Codec converts values to and from the bytes stored in a Cache.
// Implementations must support concurrent calls if the cache is shared.
type Codec[T any] interface {
	Encode(T) ([]byte, error)
	Decode([]byte) (T, error)
}

type jsonCodec[T any] struct{}

func (jsonCodec[T]) Encode(value T) ([]byte, error) { return json.Marshal(value) }

func (jsonCodec[T]) Decode(data []byte) (T, error) {
	var value T
	err := json.Unmarshal(data, &value)
	return value, err
}

// TypedCache is a typed view of a Cache. It shares keys and entries with the original.
type TypedCache[T any] struct {
	cache *Cache
	codec Codec[T]
}

// NewTyped wraps cache, using JSON if codec is nil.
func NewTyped[T any](cache *Cache, codec Codec[T]) *TypedCache[T] {
	if codec == nil {
		codec = jsonCodec[T]{}
	}
	return &TypedCache[T]{cache: cache, codec: codec}
}

// Set encodes value before storing it. A zero TTL means no expiration.
func (c *TypedCache[T]) Set(key []byte, value T, ttl time.Duration) error {
	if c == nil || c.cache == nil {
		return ErrNotInitialized
	}
	data, err := c.codec.Encode(value)
	if err != nil {
		return err
	}
	return c.cache.Set(key, data, ttl)
}

// Get returns the zero value of T on error. Decode errors wrap both
// ErrCorrupted and the underlying codec error for errors.Is and errors.As.
func (c *TypedCache[T]) Get(key []byte) (T, error) {
	var zero T
	if c == nil {
		return zero, ErrNotInitialized
	}
	data, err := c.cache.Get(key)
	if err != nil {
		return zero, err
	}
	value, err := c.codec.Decode(data)
	if err != nil {
		return zero, fmt.Errorf("%w: %w", ErrCorrupted, err)
	}
	return value, nil
}

// Delete removes key from the underlying cache.
func (c *TypedCache[T]) Delete(key []byte) error {
	if c == nil {
		return ErrNotInitialized
	}
	return c.cache.Delete(key)
}
