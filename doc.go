// Package zzcache provides a sharded in-memory key/value cache
// with per-entry TTL and pluggable stores.
//
// Entries are distributed across shards by a hash of the key (CRC32 by
// default, or a faster stdlib-backed MapHash / custom Hasher via Options);
// each shard has its own lock, so operations on different keys do not
// contend. The store behind each shard is pluggable: the default is a
// Go map, "radix" switches to a radix tree (useful for prefix-shaped
// keys).
//
// Basic usage:
//
//	c, err := zzcache.New(512, "")
//	if err != nil {
//		return err
//	}
//	if err := c.Set([]byte("key"), []byte("value"), time.Minute); err != nil {
//		return err
//	}
//	value, err := c.Get([]byte("key"))
//	if errors.Is(err, zzcache.ErrExpired) {
//		// the entry existed but its TTL elapsed and it was evicted
//	}
//
// A zero duration passed to Set means the entry never expires.
// Use NewWithOptions to configure bounded per-shard LRU eviction or a
// custom Hasher (MaxEntries: 0 disables capacity-based eviction;
// EvictionDefault selects EvictionLRU when MaxEntries > 0; Hasher nil
// selects CRC32):
//
//	c, err := zzcache.NewWithOptions(zzcache.Options{
//		Shards:         64,
//		MaxEntries:     1024,
//		EvictionPolicy: zzcache.EvictionLRU,
//		Hasher:         zzcache.NewMapHash(),
//	})
//
// Expired entries are evicted on read; a background janitor can evict
// them without reads:
//
//	stop := c.StartCleanup(time.Minute)
//	defer stop()
//
// Stats reports hits, misses, capacity evictions, deletes, expirations and
// the current number of entries. With Options.TrackLatency set, GetLatency
// and SetLatency also summarize the recent Get and Set latencies as
// nearest-rank percentiles; Options.LatencySampleEvery > 1 times only one
// operation out of every N. The subpackage
// github.com/saromanov/zzcache/prometheus exposes Stats as Prometheus metrics.
package zzcache
