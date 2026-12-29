# zzcache

[![CI](https://github.com/saromanov/zzcache/actions/workflows/go.yml/badge.svg)](https://github.com/saromanov/zzcache/actions/workflows/go.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/saromanov/zzcache.svg)](https://pkg.go.dev/github.com/saromanov/zzcache)
[![Go Report Card](https://goreportcard.com/badge/github.com/saromanov/zzcache)](https://goreportcard.com/report/github.com/saromanov/zzcache)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

A sharded in-memory key/value cache for Go with per-entry TTL and pluggable stores.

Keys are distributed across shards by a hash of the key (`CRC32` by default, or
a faster `hash/maphash`-backed `MapHash` / custom `Hasher` via `Options`); each
shard owns its own lock and store instance, so operations on different keys do
not contend. Expired entries are evicted on read and optionally by a background
janitor.

## Features

- Sharded: per-shard locks and per-shard store instances
- Pluggable shard hashers: `CRC32` (default), `MapHash` (stdlib `hash/maphash`), or custom via the `Hasher` interface
- Per-entry TTL, zero duration means no expiration
- Optional bounded capacity (`MaxEntries`) with per-shard LRU eviction
- Expired entry eviction on read + optional background janitor
- Pluggable stores: default Go map, `radix` (prefix-friendly tree), custom via the `Store` interface
- Sentinel errors (`ErrNotFound`, `ErrExpired`, ...) for `errors.Is`
- `Count`, `Keys`, `KeysPrefix`, `Flush`, `Stats` (hits/misses/evictions/deletes/expirations/entries, optional latency percentiles), `Expirations`
- Optional Prometheus exporter in the `prometheus` subpackage
- Race-detector clean; the core package depends only on `go-radix` (the `prometheus` subpackage adds the Prometheus client)

## Installation

```
go get github.com/saromanov/zzcache
```

## Usage

```go
package main

import (
	"errors"
	"fmt"
	"time"

	"github.com/saromanov/zzcache"
)

func main() {
	c, err := zzcache.New(512, "")
	if err != nil {
		panic(err)
	}

	if err := c.Set([]byte("key"), []byte("value"), time.Minute); err != nil {
		panic(err)
	}

	value, err := c.Get([]byte("key"))
	if err != nil {
		panic(err)
	}
	fmt.Println(string(value)) // value

	// Zero duration: the entry never expires.
	_ = c.Set([]byte("forever"), []byte("v"), 0)

	// Expired entries return ErrExpired and are evicted.
	_, err = c.Get([]byte("missing"))
	if errors.Is(err, zzcache.ErrNotFound) {
		fmt.Println("no such key")
	}
}
```

With the radix store (keeps keys in a prefix tree):

```go
c, err := zzcache.New(512, "radix")
```

### Bounded cache (LRU eviction)

Use `NewWithOptions` to bound total entries across shards with per-shard LRU
eviction. Setting `MaxEntries: 0` disables capacity-based eviction. When
`MaxEntries` is greater than zero, capacity is distributed across shards (and
effective shard count is capped at `MaxEntries` if `MaxEntries < Shards`) so
total entries never exceed `MaxEntries`. `EvictionDefault` (the zero value of
`EvictionPolicy`) selects `EvictionLRU`.

```go
c, err := zzcache.NewWithOptions(zzcache.Options{
	Shards:         64,
	StoreType:      "",
	MaxEntries:     1024,
	EvictionPolicy: zzcache.EvictionLRU,
})
if err != nil {
	panic(err)
}
```

### Hasher

`CRC32` is used by default for compatibility. To use a faster, zero-dependency
stdlib `hash/maphash` hasher (with a random per-instance seed that resists
predictable shard collisions), pass `NewMapHash()` or any custom `Hasher` via
`Options.Hasher`:

```go
c, err := zzcache.NewWithOptions(zzcache.Options{
	Shards: 512,
	Hasher: zzcache.NewMapHash(),
})
if err != nil {
	panic(err)
}
```

Compare `CRC32` and `MapHash` directly with
`go test -run '^$' -bench 'BenchmarkHasher' -benchmem`.

### Stats

`Stats()` returns a snapshot of the cache counters and state:

| Field | Meaning |
| --- | --- |
| `Hits` | `Get` calls that returned a stored value |
| `Misses` | `Get` calls that found no live value |
| `Evictions` | entries evicted to stay within `MaxEntries` |
| `Deletes` | `Delete` calls that returned no error |
| `Expirations` | entries evicted because their TTL elapsed (on read or by the janitor) |
| `Entries` | current number of stored entries (same as `Count()`) |
| `GetLatency`, `SetLatency` | sampled latency percentiles, zero unless `TrackLatency` is set |

Latency tracking is opt-in. With `Options.TrackLatency` set, every shard keeps
a fixed-size ring of its 128 most recent `Get` and `Set` latencies, and `Stats`
reports nearest-rank `P50`, `P95` and `P99` (`LatencyStats`) over the pooled
samples. Set `Options.LatencySampleEvery` to N to time only every Nth `Get` and
every Nth `Set`; the other operations do not read the clock at all.

```go
c, err := zzcache.NewWithOptions(zzcache.Options{
	Shards:             64,
	TrackLatency:       true,
	LatencySampleEvery: 16,
})
if err != nil {
	panic(err)
}
// ... use the cache ...
st := c.Stats()
fmt.Println(st.Entries, st.GetLatency.P99, st.SetLatency.P99)
```

### Prometheus

The `prometheus` subpackage exposes `Stats` as Prometheus metrics while the
core `zzcache` package stays free of the client dependency:

```go
import (
	"github.com/prometheus/client_golang/prometheus"
	zzprom "github.com/saromanov/zzcache/prometheus"
)

prometheus.MustRegister(zzprom.NewCollector(c))
```

Metrics: the counters `zzcache_hits_total`, `zzcache_misses_total`,
`zzcache_evictions_total`, `zzcache_deletes_total`, `zzcache_expirations_total`,
the gauge `zzcache_entries`, and, when latency tracking is enabled and samples
exist, the gauges `zzcache_get_latency_seconds` and
`zzcache_set_latency_seconds` with a `quantile` label of `0.5`, `0.95` or `0.99`.
Every scrape reads a fresh `Stats` snapshot. To tell several caches apart on one
registry, wrap the registerer with `prometheus.WrapRegistererWith`.

### Typed values

Wrap an existing cache with `NewTyped`. Pass `nil` for JSON or supply a
`Codec[T]` with `Encode(T) ([]byte, error)` and `Decode([]byte) (T, error)`.

```go
type User struct{ Name string }
users := zzcache.NewTyped[User](c, nil)
key := []byte("user:1")
if err := users.Set(key, User{Name: "Sam"}, time.Minute); err != nil {
	panic(err)
}
user, err := users.Get(key)
if err != nil {
	panic(err)
}
fmt.Println(user.Name) // Sam
```

The wrapper shares the original keys, TTLs and deletions. Encoding errors
leave the previous entry intact. On decode failure, `Get` returns the zero
value and an error that matches `zzcache.ErrCorrupted` and wraps the codec
error. Compare JSON with pre-encoded bytes using
`go test -run '^$' -bench BenchmarkTypedRoundTrip -benchmem`.

## API

| Method | Description |
| --- | --- |
| `New(size uint32, storeType string) (*Cache, error)` | Create a cache with `size` shards; store type `""` (map) or `"radix"` |
| `NewWithOptions(opts Options) (*Cache, error)` | Create a cache with optional `MaxEntries` (`0` disables eviction), `EvictionPolicy` (`EvictionDefault` selects `EvictionLRU`), `Hasher` (`nil` selects `CRC32`), `TrackLatency`, and `LatencySampleEvery` |
| `Set(key, value []byte, d time.Duration) error` | Insert an entry; `d == 0` means no expiration |
| `Get(key []byte) ([]byte, error)` | Fetch an entry; `ErrNotFound` / `ErrExpired` |
| `Delete(key []byte) error` | Remove an entry; deleting a missing key is not an error |
| `Count() int` | Number of stored entries |
| `Keys() [][]byte` | Stored keys (order not defined) |
| `KeysPrefix(prefix []byte) [][]byte` | Stored keys starting with a byte prefix, in any order |
| `Flush()` | Remove all entries |
| `Stats() Stats` | Accumulated `Hits` / `Misses` / `Evictions` / `Deletes` / `Expirations`, current `Entries`, and optional `GetLatency` / `SetLatency` percentiles |
| `Expirations() uint64` | Entries removed by reads or background cleanup because their TTL elapsed, excluding capacity evictions and manual deletions |
| `StartCleanup(interval time.Duration) (stop func())` | Start a background janitor evicting expired entries |

Values are copied on `Set` and on `Get`: mutating a slice after `Set` or after
`Get` never corrupts the cache or other readers.

`c.KeysPrefix([]byte("user:"))` walks the matching subtree in each radix shard.
The map store scans all entries. An empty prefix matches all keys. Both `Keys`
and `KeysPrefix` include expired entries until they are evicted.

Keys are limited to 64 KB. Custom stores can implement `PrefixingStore` to avoid
scanning all entries with `Range`. Without `Range`, `Count`/`Keys`/`KeysPrefix`/`Flush`
and the janitor are no-ops.

## Benchmarks

Go 1.25, linux/amd64, i7-9750H (512 shards, 10k preloaded keys, 128-byte values):

```
BenchmarkSet            	 3936043	       337.7 ns/op
BenchmarkSetParallel    	11405809	        99.6 ns/op
BenchmarkGet            	 4502907	       284.0 ns/op
BenchmarkGetParallel    	17167645	        75.5 ns/op
BenchmarkSetGetMixed    	 6725863	       186.5 ns/op
BenchmarkDelete         	 1798306	       576.0 ns/op
```

Reproduce with `go test -run XXX -bench . -benchtime=1s ./...`.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Pull requests are welcome.

## License

MIT — see [LICENSE](LICENSE).
