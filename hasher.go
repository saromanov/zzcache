package zzcache

import (
	"hash/crc32"
	"hash/maphash"
)

var defaultMapHashSeed = maphash.MakeSeed()

// Hasher provides implementation of the hash function
type Hasher interface {
	Do([]byte) uint32
}

// CRC32 provides implementation of using golang
// crc32 algorithm
type CRC32 struct {
}

// Do returns CRC32 checksum
func (c *CRC32) Do(b []byte) uint32 {
	return crc32.ChecksumIEEE(b)
}

// MapHash implements Hasher using the standard library hash/maphash package.
// It is faster than CRC32 and uses a random per-process seed to avoid
// predictable shard collisions.
//
// Use NewMapHash to create an instance with its own random seed.
// A zero-value MapHash is also safe to use and falls back to a shared
// process-wide seed. MapHash is safe for concurrent use by multiple goroutines.
type MapHash struct {
	seed maphash.Seed
}

// NewMapHash returns a MapHash initialized with a fresh random seed.
func NewMapHash() *MapHash {
	return &MapHash{
		seed: maphash.MakeSeed(),
	}
}

// Do returns a 32-bit hash derived by XOR-folding the 64-bit maphash digest.
func (m *MapHash) Do(b []byte) uint32 {
	var seed maphash.Seed
	if m != nil {
		seed = m.seed
	}
	if seed == (maphash.Seed{}) {
		seed = defaultMapHashSeed
	}
	h := maphash.Bytes(seed, b)
	return uint32(h ^ (h >> 32))
}
