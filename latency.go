package zzcache

import (
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// latencySamples is the number of recent latency samples kept per shard
// and operation. It bounds the memory used by latency tracking
// (8 bytes per sample) and sets the resolution of the percentile estimates.
const latencySamples = 128

// LatencyStats summarizes sampled Get or Set latencies. The zero value
// means latency tracking is disabled or no sample has been recorded yet.
type LatencyStats struct {
	// Samples is the number of latency samples the percentiles are based on.
	Samples uint64
	// P50, P95 and P99 are nearest-rank percentiles of the sampled latencies.
	P50 time.Duration
	P95 time.Duration
	P99 time.Duration
}

// latencyRing is a fixed-size ring buffer of latency samples in nanoseconds.
// record and snapshot are serialized by a per-ring mutex, so a snapshot never
// observes a reserved slot before its sample is written. The sampled-operation
// selector (seen) remains atomic and lock-free.
type latencyRing struct {
	mu      sync.Mutex
	samples [latencySamples]uint64
	next    uint64
	seen    atomic.Uint64
	every   uint64
}

func newLatencyRing(every uint64) *latencyRing {
	return &latencyRing{every: every}
}

// enabled reports whether the current operation should be timed.
// With every > 1 only one operation out of every N is selected, so the
// clock is not read for the others at all. It is safe on a nil ring.
func (r *latencyRing) enabled() bool {
	if r == nil {
		return false
	}
	if r.every <= 1 {
		return true
	}
	return (r.seen.Add(1)-1)%r.every == 0
}

// record stores one measured latency, overwriting the oldest sample.
func (r *latencyRing) record(d time.Duration) {
	r.mu.Lock()
	slot := r.next
	r.next++
	r.samples[slot&(latencySamples-1)] = uint64(d)
	r.mu.Unlock()
}

// snapshot returns the recorded samples in no particular order.
func (r *latencyRing) snapshot() []uint64 {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	n := r.next
	if n > latencySamples {
		n = latencySamples
	}
	out := make([]uint64, int(n))
	copy(out, r.samples[:int(n)])
	return out
}

// summarizeLatency sorts samples in place and computes nearest-rank
// percentiles: the P-th percentile is the sample at rank ceil(P/100*n).
func summarizeLatency(samples []uint64) LatencyStats {
	if len(samples) == 0 {
		return LatencyStats{}
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	n := len(samples)
	rank := func(p int) time.Duration {
		idx := (n*p+99)/100 - 1
		if idx < 0 {
			idx = 0
		}
		return time.Duration(samples[idx])
	}
	return LatencyStats{
		Samples: uint64(n),
		P50:     rank(50),
		P95:     rank(95),
		P99:     rank(99),
	}
}
