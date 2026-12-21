package api

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

type buildCacheCounters struct {
	mu        sync.Mutex
	hits      uint64
	misses    uint64
	evictions uint64
}

var (
	bcMetricsMu  sync.Mutex
	bcMetricsFor = map[*Server]*buildCacheCounters{}
)

func (s *Server) buildCacheMetrics() *buildCacheCounters {
	bcMetricsMu.Lock()
	defer bcMetricsMu.Unlock()
	c := bcMetricsFor[s]
	if c == nil {
		c = &buildCacheCounters{}
		bcMetricsFor[s] = c
	}
	return c
}

func (c *buildCacheCounters) recordHit() {
	c.mu.Lock()
	c.hits++
	c.mu.Unlock()
}

func (c *buildCacheCounters) recordMiss() {
	c.mu.Lock()
	c.misses++
	c.mu.Unlock()
}

func (c *buildCacheCounters) recordEvictions(n int) {
	if n <= 0 {
		return
	}
	c.mu.Lock()
	c.evictions += uint64(n)
	c.mu.Unlock()
}

// writeBuildCacheMetrics appends RailYard shared build-cache Prometheus
// metrics to the authenticated /api/admin/metrics response.
func (s *Server) writeBuildCacheMetrics(ctx context.Context, b *strings.Builder) {
	st, err := s.DB.BuildCacheStats(ctx)
	if err != nil {
		s.Log.Warn("build-cache metrics", "err", err)
		return
	}
	c := s.buildCacheMetrics()
	c.mu.Lock()
	hits, misses, evictions := c.hits, c.misses, c.evictions
	c.mu.Unlock()

	g := func(name, help, typ string, val any) {
		fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s %s\n%s %v\n", name, help, name, typ, name, val)
	}
	g("cmo_build_cache_entries_total", "Current number of active build-cache index entries.", "gauge", st.EntriesTotal)
	g("cmo_build_cache_bytes_total", "Current total size in bytes of active build-cache index entries.", "gauge", st.BytesTotal)
	g("cmo_build_cache_hits_total", "Total build-cache metadata lookup hits since process start.", "counter", hits)
	g("cmo_build_cache_misses_total", "Total build-cache metadata lookup misses since process start.", "counter", misses)
	g("cmo_build_cache_evictions_total", "Total build-cache entries evicted since process start.", "counter", evictions)
	g("cmo_build_cache_active_leases", "Current number of active build-cache runner leases.", "gauge", st.ActiveLeases)
}
