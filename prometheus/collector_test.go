package prometheus

import (
	"testing"

	prom "github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	zzcache "github.com/saromanov/zzcache"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func gather(t *testing.T, reg *prom.Registry) map[string]*dto.MetricFamily {
	t.Helper()
	mfs, err := reg.Gather()
	require.NoError(t, err)
	out := make(map[string]*dto.MetricFamily, len(mfs))
	for _, mf := range mfs {
		out[mf.GetName()] = mf
	}
	return out
}

func counterValue(t *testing.T, mfs map[string]*dto.MetricFamily, name string) float64 {
	t.Helper()
	mf, ok := mfs[name]
	require.Truef(t, ok, "metric %s not found", name)
	require.Len(t, mf.GetMetric(), 1)
	return mf.GetMetric()[0].GetCounter().GetValue()
}

func gaugeValue(t *testing.T, mfs map[string]*dto.MetricFamily, name string) float64 {
	t.Helper()
	mf, ok := mfs[name]
	require.Truef(t, ok, "metric %s not found", name)
	require.Len(t, mf.GetMetric(), 1)
	return mf.GetMetric()[0].GetGauge().GetValue()
}

func TestCollectorCounters(t *testing.T) {
	c, err := zzcache.NewWithOptions(zzcache.Options{Shards: 2})
	require.NoError(t, err)
	require.NoError(t, c.Set([]byte("a"), []byte("v"), 0))
	_, err = c.Get([]byte("a"))
	require.NoError(t, err)
	_, err = c.Get([]byte("missing"))
	require.Error(t, err)
	require.NoError(t, c.Delete([]byte("a")))

	reg := prom.NewRegistry()
	require.NoError(t, reg.Register(NewCollector(c)))
	mfs := gather(t, reg)

	assert.Equal(t, 1.0, counterValue(t, mfs, "zzcache_hits_total"))
	assert.Equal(t, 1.0, counterValue(t, mfs, "zzcache_misses_total"))
	assert.Equal(t, 0.0, counterValue(t, mfs, "zzcache_evictions_total"))
	assert.Equal(t, 1.0, counterValue(t, mfs, "zzcache_deletes_total"))
	assert.Equal(t, 0.0, counterValue(t, mfs, "zzcache_expirations_total"))
	assert.Equal(t, 0.0, gaugeValue(t, mfs, "zzcache_entries"))
	assert.NotContains(t, mfs, "zzcache_get_latency_seconds")
	assert.NotContains(t, mfs, "zzcache_set_latency_seconds")
}

func TestCollectorLatency(t *testing.T) {
	c, err := zzcache.NewWithOptions(zzcache.Options{Shards: 1, TrackLatency: true})
	require.NoError(t, err)
	require.NoError(t, c.Set([]byte("a"), []byte("v"), 0))
	_, err = c.Get([]byte("a"))
	require.NoError(t, err)

	reg := prom.NewRegistry()
	require.NoError(t, reg.Register(NewCollector(c)))
	mfs := gather(t, reg)

	for _, name := range []string{"zzcache_get_latency_seconds", "zzcache_set_latency_seconds"} {
		mf, ok := mfs[name]
		require.Truef(t, ok, "metric %s not found", name)
		require.Len(t, mf.GetMetric(), 3)
		seen := map[string]bool{}
		for _, m := range mf.GetMetric() {
			var quantile string
			for _, l := range m.GetLabel() {
				if l.GetName() == "quantile" {
					quantile = l.GetValue()
				}
			}
			seen[quantile] = true
			assert.GreaterOrEqual(t, m.GetGauge().GetValue(), 0.0)
		}
		assert.Equal(t, map[string]bool{"0.5": true, "0.95": true, "0.99": true}, seen)
	}
}

func TestCollectorNilCache(t *testing.T) {
	reg := prom.NewRegistry()
	require.NoError(t, reg.Register(NewCollector(nil)))
	mfs := gather(t, reg)
	assert.Equal(t, 0.0, counterValue(t, mfs, "zzcache_hits_total"))
	assert.Equal(t, 0.0, gaugeValue(t, mfs, "zzcache_entries"))
	assert.NotContains(t, mfs, "zzcache_get_latency_seconds")
}
