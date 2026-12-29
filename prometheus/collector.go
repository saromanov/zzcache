// Package prometheus exposes zzcache statistics as Prometheus metrics.
//
// It is a separate package so the core zzcache package keeps no dependency
// on the Prometheus client library. Register a Collector with the registerer
// that serves the scrape endpoint:
//
//	c, err := zzcache.New(64, "")
//	if err != nil {
//		return err
//	}
//	prometheus.MustRegister(zzprom.NewCollector(c))
//
// Every scrape takes a fresh cache.Stats snapshot. The latency metrics are
// only reported when the cache was created with Options.TrackLatency and at
// least one sample has been recorded.
//
// To tell several caches apart on the same registry, wrap the registerer:
//
//	prometheus.WrapRegistererWith(prometheus.Labels{"cache": "users"}, reg).
//		MustRegister(zzprom.NewCollector(c))
package prometheus

import (
	"time"

	prom "github.com/prometheus/client_golang/prometheus"
	zzcache "github.com/saromanov/zzcache"
)

// Collector implements prometheus.Collector for a zzcache.Cache.
type Collector struct {
	cache *zzcache.Cache

	hits        *prom.Desc
	misses      *prom.Desc
	evictions   *prom.Desc
	deletes     *prom.Desc
	expirations *prom.Desc
	entries     *prom.Desc
	getLatency  *prom.Desc
	setLatency  *prom.Desc
}

// NewCollector returns a Collector that reports the statistics of c.
// A nil cache is valid and reports zero values.
func NewCollector(c *zzcache.Cache) *Collector {
	return &Collector{
		cache: c,
		hits: prom.NewDesc(
			"zzcache_hits_total",
			"Total number of Get calls that returned a stored value.",
			nil, nil,
		),
		misses: prom.NewDesc(
			"zzcache_misses_total",
			"Total number of Get calls that found no live value.",
			nil, nil,
		),
		evictions: prom.NewDesc(
			"zzcache_evictions_total",
			"Total number of entries evicted to stay within MaxEntries.",
			nil, nil,
		),
		deletes: prom.NewDesc(
			"zzcache_deletes_total",
			"Total number of Delete calls that returned no error.",
			nil, nil,
		),
		expirations: prom.NewDesc(
			"zzcache_expirations_total",
			"Total number of entries evicted because their TTL elapsed.",
			nil, nil,
		),
		entries: prom.NewDesc(
			"zzcache_entries",
			"Current number of stored entries.",
			nil, nil,
		),
		getLatency: prom.NewDesc(
			"zzcache_get_latency_seconds",
			"Sampled Get latency percentiles over the recent window.",
			[]string{"quantile"}, nil,
		),
		setLatency: prom.NewDesc(
			"zzcache_set_latency_seconds",
			"Sampled Set latency percentiles over the recent window.",
			[]string{"quantile"}, nil,
		),
	}
}

// Describe implements prometheus.Collector.
func (c *Collector) Describe(ch chan<- *prom.Desc) {
	ch <- c.hits
	ch <- c.misses
	ch <- c.evictions
	ch <- c.deletes
	ch <- c.expirations
	ch <- c.entries
	ch <- c.getLatency
	ch <- c.setLatency
}

// Collect implements prometheus.Collector.
func (c *Collector) Collect(ch chan<- prom.Metric) {
	st := c.cache.Stats()
	ch <- prom.MustNewConstMetric(c.hits, prom.CounterValue, float64(st.Hits))
	ch <- prom.MustNewConstMetric(c.misses, prom.CounterValue, float64(st.Misses))
	ch <- prom.MustNewConstMetric(c.evictions, prom.CounterValue, float64(st.Evictions))
	ch <- prom.MustNewConstMetric(c.deletes, prom.CounterValue, float64(st.Deletes))
	ch <- prom.MustNewConstMetric(c.expirations, prom.CounterValue, float64(st.Expirations))
	ch <- prom.MustNewConstMetric(c.entries, prom.GaugeValue, float64(st.Entries))
	collectLatency(ch, c.getLatency, st.GetLatency)
	collectLatency(ch, c.setLatency, st.SetLatency)
}

func collectLatency(ch chan<- prom.Metric, desc *prom.Desc, ls zzcache.LatencyStats) {
	if ls.Samples == 0 {
		return
	}
	for _, q := range []struct {
		quantile string
		value    time.Duration
	}{
		{"0.5", ls.P50},
		{"0.95", ls.P95},
		{"0.99", ls.P99},
	} {
		ch <- prom.MustNewConstMetric(desc, prom.GaugeValue, q.value.Seconds(), q.quantile)
	}
}
