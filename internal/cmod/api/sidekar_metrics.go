package api

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

type sidekarMCPKey struct{ method, tool, status string }

type sidekarMetrics struct {
	mu            sync.Mutex
	snapHits      map[string]uint64
	invalidations map[string]uint64
	mcpCalls      map[sidekarMCPKey]uint64
}

var (
	sidekarMetricsMu  sync.Mutex
	sidekarMetricsFor = map[*Server]*sidekarMetrics{}
)

func (s *Server) sidekarMetrics() *sidekarMetrics {
	sidekarMetricsMu.Lock()
	defer sidekarMetricsMu.Unlock()
	sm := sidekarMetricsFor[s]
	if sm == nil {
		sm = &sidekarMetrics{
			snapHits:      map[string]uint64{},
			invalidations: map[string]uint64{},
			mcpCalls:      map[sidekarMCPKey]uint64{},
		}
		sidekarMetricsFor[s] = sm
	}
	return sm
}

func (s *Server) incSnapshotHit(result string) {
	sm := s.sidekarMetrics()
	sm.mu.Lock()
	sm.snapHits[result]++
	sm.mu.Unlock()
}

func (s *Server) incSnapshotInvalidation(source string, count int64) {
	if count <= 0 {
		return
	}
	sm := s.sidekarMetrics()
	sm.mu.Lock()
	sm.invalidations[source] += uint64(count)
	sm.mu.Unlock()
}

func (s *Server) incMCPCall(method, tool, status string) {
	sm := s.sidekarMetrics()
	sm.mu.Lock()
	sm.mcpCalls[sidekarMCPKey{method: method, tool: tool, status: status}]++
	sm.mu.Unlock()
}

func (s *Server) writeSidekarMetrics(b *strings.Builder, ctx context.Context) {
	g := func(name, help, kind string) {
		fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, kind)
	}
	total, stale, err := s.DB.CountProjectSnapshots(ctx)
	if err == nil {
		g("cmo_sidekar_snapshots_total", "Cached SideKar project status snapshots.", "gauge")
		fmt.Fprintf(b, "cmo_sidekar_snapshots_total %d\n", total)
		g("cmo_sidekar_snapshots_stale", "Cached SideKar project status snapshots currently stale.", "gauge")
		fmt.Fprintf(b, "cmo_sidekar_snapshots_stale %d\n", stale)
	}

	sm := s.sidekarMetrics()
	sm.mu.Lock()
	defer sm.mu.Unlock()

	g("cmo_sidekar_snapshot_hits_total", "SideKar project snapshot lookups by result.", "counter")
	hitKeys := make([]string, 0, len(sm.snapHits))
	for k := range sm.snapHits {
		hitKeys = append(hitKeys, k)
	}
	sort.Strings(hitKeys)
	for _, k := range hitKeys {
		fmt.Fprintf(b, "cmo_sidekar_snapshot_hits_total{result=\"%s\"} %d\n", esc(k), sm.snapHits[k])
	}

	g("cmo_sidekar_snapshot_invalidations_total", "SideKar project snapshot invalidations by source.", "counter")
	invKeys := make([]string, 0, len(sm.invalidations))
	for k := range sm.invalidations {
		invKeys = append(invKeys, k)
	}
	sort.Strings(invKeys)
	for _, k := range invKeys {
		fmt.Fprintf(b, "cmo_sidekar_snapshot_invalidations_total{source=\"%s\"} %d\n", esc(k), sm.invalidations[k])
	}

	g("cmo_sidekar_mcp_calls_total", "SideKar MCP JSON-RPC calls by method, tool, and status.", "counter")
	mcpKeys := make([]sidekarMCPKey, 0, len(sm.mcpCalls))
	for k := range sm.mcpCalls {
		mcpKeys = append(mcpKeys, k)
	}
	sort.Slice(mcpKeys, func(i, j int) bool {
		a, c := mcpKeys[i], mcpKeys[j]
		return a.method+"|"+a.tool+"|"+a.status < c.method+"|"+c.tool+"|"+c.status
	})
	for _, k := range mcpKeys {
		fmt.Fprintf(b, "cmo_sidekar_mcp_calls_total{method=\"%s\",tool=\"%s\",status=\"%s\"} %d\n",
			esc(k.method), esc(k.tool), esc(k.status), sm.mcpCalls[k])
	}
}
