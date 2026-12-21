package api

import (
	"strings"
	"testing"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/config"
)

func TestPersistenceDiskSafetyMonitoringAndPrometheus(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.NodeToken = "node-secret-for-tests" })
	u := e.user("disk-user@cache.example")
	inst := u.do("POST", "/api/instances", map[string]any{"name": "disk-guarded", "memory_mb": 256}).want(t, 201)
	id := inst.m["id"].(string)

	n := e.client()
	n.bearer = "node-secret-for-tests"
	n.do("POST", "/api/nodes/heartbeat", map[string]any{
		"name":    "node-disk",
		"version": "0.1.0",
		"healthy": true,
		"disk":    map[string]any{"path": "/var/lib/cmo", "total_bytes": 1000000000, "free_bytes": 100000000, "used_pct": 90.0},
	}).want(t, 204)

	n.do("POST", "/api/nodes/report", map[string]any{
		"node": "node-disk",
		"instances": []map[string]any{{
			"instance_id":       id,
			"status":            "running",
			"used_memory_bytes": 1048576,
			"max_memory_bytes":  268435456,
			"disk_free_bytes":   100000000,
			"disk_total_bytes":  1000000000,
			"persist_bytes":     450000000,
			"persist_max_bytes": 500000000,
			"disk_guard_active": true,
			"disk_guard_reason": "free disk headroom below cmo-disk-min-free",
			"disk_guard_trips":  4,
			"disk_pruned_files": 2,
		}},
	}).want(t, 200)

	// Monitoring overview surfaces disk telemetry, host disk, and a critical alert.
	ov := u.do("GET", "/api/monitoring/overview", nil).want(t, 200)
	if !strings.Contains(ov.raw, "Persistence disk safety guard active") {
		t.Fatalf("expected critical disk guard alert, got %s", ov.raw)
	}
	if !strings.Contains(ov.raw, "disk_guard_active") || !strings.Contains(ov.raw, "persist_bytes") {
		t.Fatalf("expected disk telemetry in overview, got %s", ov.raw)
	}

	// Authenticated Prometheus endpoint exposes persistence disk safety metrics.
	pm := n.do("GET", "/api/admin/metrics", nil).want(t, 200)
	for _, metric := range []string{
		"cmo_persistence_disk_free_bytes",
		"cmo_persistence_disk_used_pct",
		"cmo_persistence_dir_bytes",
		"cmo_persistence_cap_bytes",
		"cmo_persistence_guard_active",
		"cmo_persistence_guard_blocked_total",
		"cmo_persistence_pruned_files_total",
	} {
		if !strings.Contains(pm.raw, metric) {
			t.Fatalf("missing Prometheus metric %s in output", metric)
		}
	}

	// Unauthenticated request to Prometheus endpoint must remain 401.
	e.client().do("GET", "/api/admin/metrics", nil).want(t, 401)
}
