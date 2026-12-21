package api

import (
	"context"
	"encoding/json"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	rp "github.com/GoDeskHQ/Cache-Me-Outside/internal/resp"
)

// User-scoped monitoring: health and telemetry for the caller's own
// instances, a rolling sample buffer per instance, threshold alerts and a
// Grafana dashboard. Platform-wide metrics stay under /api/admin.

const monSamples = 360

type monSample struct {
	T         int64   `json:"t"`
	OpsPerSec float64 `json:"ops_per_sec"`
	UsedBytes int64   `json:"used_memory_bytes"`
	HitRatio  float64 `json:"hit_ratio"`
	Clients   int64   `json:"connected_clients"`
	LatencyMs float64 `json:"latency_ms"`
}

type monitor struct {
	mu      sync.Mutex
	samples map[string][]monSample
}

var monitors sync.Map // *Server -> *monitor

func (s *Server) mon() *monitor {
	m, _ := monitors.LoadOrStore(s, &monitor{samples: map[string][]monSample{}})
	return m.(*monitor)
}

func (m *monitor) add(id string, x monSample) []monSample {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.samples[id]
	if n := len(a); n > 0 && x.T-a[n-1].T < 2 {
		a[n-1] = x
	} else {
		a = append(a, x)
	}
	if len(a) > monSamples {
		a = a[len(a)-monSamples:]
	}
	m.samples[id] = a
	return append([]monSample(nil), a...)
}

// pingLatency times one PING round trip; an auth error still counts as a reply.
func pingLatency(ctx context.Context, o rp.Options) (float64, bool) {
	o.Username, o.Password, o.Timeout = "", "", 2*time.Second
	start := time.Now()
	c, err := rp.Dial(ctx, o)
	if err != nil {
		return 0, false
	}
	defer c.Close()
	if _, err := c.Do("PING"); err != nil {
		return 0, false
	}
	return float64(time.Since(start).Microseconds()) / 1000, true
}

type slowEntry struct {
	ID         int64    `json:"id"`
	At         int64    `json:"at"`
	DurationUs int64    `json:"duration_us"`
	Command    []string `json:"command"`
}

type monAlert struct {
	Level    string `json:"level"`
	Instance string `json:"instance"`
	Message  string `json:"message"`
}

type monRow struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Status          string            `json:"status"`
	Health          string            `json:"health"`
	Source          string            `json:"source"`
	Encryption      string            `json:"encryption"`
	TLS             bool              `json:"tls"`
	MaxBytes        int64             `json:"max_memory_bytes"`
	UsedBytes       int64             `json:"used_memory_bytes"`
	Keys            int64             `json:"keys"`
	OpsPerSec       float64           `json:"ops_per_sec"`
	HitRatio        float64           `json:"hit_ratio"`
	Clients         int64             `json:"connected_clients"`
	LatencyMs       float64           `json:"latency_ms"`
	Reachable       bool              `json:"reachable"`
	DiskFreeBytes   int64             `json:"disk_free_bytes,omitempty"`
	DiskTotalBytes  int64             `json:"disk_total_bytes,omitempty"`
	PersistBytes    int64             `json:"persist_bytes,omitempty"`
	PersistMaxBytes int64             `json:"persist_max_bytes,omitempty"`
	DiskGuardActive bool              `json:"disk_guard_active,omitempty"`
	DiskGuardReason string            `json:"disk_guard_reason,omitempty"`
	UpdatedAt       int64             `json:"updated_at"`
	Info            map[string]string `json:"info,omitempty"`
	Slowlog         []slowEntry       `json:"slowlog"`
	Series          []monSample       `json:"series"`
}

func (s *Server) monitoringOverview(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	is, err := s.DB.Instances(r.Context(), u.ID)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	live := r.URL.Query().Get("instance")
	now := time.Now().Unix()
	m := s.mon()
	rows := []monRow{}
	alerts := []monAlert{}
	nodes, _ := s.DB.Nodes(r.Context(), 2*time.Minute)
	nodeBy := map[string]store.Node{}
	for _, n := range nodes {
		nodeBy[n.Name] = n
	}
	hostSeen := map[string]bool{}
	hosts := []monHost{}
	var used, max, keys, clients int64
	var ops float64
	running := 0
	for k := range is {
		i := &is[k]
		x := monRow{ID: i.ID, Name: i.Name, Status: i.Status, TLS: s.Cfg.InstanceTLS, MaxBytes: int64(i.MemoryMB) << 20, Encryption: "off", Slowlog: []slowEntry{}}
		if i.EncryptionKeyRef != "" {
			x.Encryption = i.EncryptionProvider
		}
		var node *store.Node
		if o, err := s.DB.ObservedFor(r.Context(), i.ID); err == nil {
			if n, ok := nodeBy[o.Node]; ok {
				node = &n
				if !hostSeen[n.Name] {
					hostSeen[n.Name] = true
					hosts = append(hosts, monHost{Name: n.Name, Healthy: n.Healthy && !n.Stale, Settling: n.Settling, LastStunMs: n.LastStunMs, Platform: n.Platform, Disk: n.Disk})
				}
			}
		}
		if o, err := s.DB.ObservedFor(r.Context(), i.ID); err == nil && now-o.UpdatedAt < 300 {
			x.Source, x.UsedBytes, x.Keys, x.OpsPerSec, x.HitRatio, x.Clients, x.UpdatedAt = "agent", o.UsedMemoryBytes, o.Keys, o.OpsPerSec, o.HitRatio, o.ConnectedClients, o.UpdatedAt
			x.DiskFreeBytes, x.DiskTotalBytes, x.PersistBytes, x.PersistMaxBytes, x.DiskGuardActive, x.DiskGuardReason = o.DiskFreeBytes, o.DiskTotalBytes, o.PersistBytes, o.PersistMaxBytes, o.DiskGuardActive, o.DiskGuardReason
			if o.MaxMemoryBytes > 0 {
				x.MaxBytes = o.MaxMemoryBytes
			}
		} else if pm, err := s.Prov.Metrics(r.Context(), i); err == nil {
			x.Source, x.UsedBytes, x.Keys, x.OpsPerSec, x.HitRatio, x.Clients, x.UpdatedAt = pm.Source, pm.UsedMemoryBytes, pm.Keys, pm.OpsPerSec, pm.HitRatio, pm.ConnectedClients, now
			if pm.MaxMemoryBytes > 0 {
				x.MaxBytes = pm.MaxMemoryBytes
			}
		}
		o := s.instOptions(i, "", "")
		if i.Status == "running" {
			x.LatencyMs, x.Reachable = pingLatency(r.Context(), o)
		}
		if live == i.ID {
			s.liveDetail(r, &x, o)
		}
		switch {
		case i.Status != "running":
			x.Health = "stopped"
		case !x.Reachable && node != nil && node.Settling:
			// The host is settling after a live migration or pause: hold the
			// alarm instead of paging for a stun that is already over.
			x.Health = "migrating"
			alerts = append(alerts, monAlert{"info", i.Name, "Host " + node.Name + " is settling after a live migration or pause; alarms are held for up to 90 seconds."})
		case !x.Reachable:
			x.Health = "unreachable"
			alerts = append(alerts, monAlert{"critical", i.Name, "Instance is not answering on its endpoint."})
		default:
			x.Health = "healthy"
		}
		if x.MaxBytes > 0 && float64(x.UsedBytes)/float64(x.MaxBytes) > 0.8 {
			x.Health = "degraded"
			alerts = append(alerts, monAlert{"warning", i.Name, "Memory above 80% of the limit (" + strconv.Itoa(int(float64(x.UsedBytes)*100/float64(x.MaxBytes))) + "%)."})
		}
		if x.OpsPerSec > 1 && x.HitRatio < 0.5 {
			alerts = append(alerts, monAlert{"warning", i.Name, "Hit ratio below 50%; check key TTLs and eviction."})
		}
		if x.LatencyMs > 50 {
			alerts = append(alerts, monAlert{"warning", i.Name, "Round-trip latency above 50 ms."})
		}
		if x.DiskGuardActive {
			x.Health = "degraded"
			msg := "Persistence disk safety guard is active."
			if x.DiskGuardReason != "" {
				msg = "Persistence disk safety guard active: " + x.DiskGuardReason
			}
			alerts = append(alerts, monAlert{"critical", i.Name, msg})
		} else if x.PersistMaxBytes > 0 && float64(x.PersistBytes)/float64(x.PersistMaxBytes) > 0.8 {
			alerts = append(alerts, monAlert{"warning", i.Name, "Persistence storage above 80% of cap (" + strconv.Itoa(int(float64(x.PersistBytes)*100/float64(x.PersistMaxBytes))) + "%)."})
		} else if x.DiskTotalBytes > 0 && float64(x.DiskFreeBytes)/float64(x.DiskTotalBytes) < 0.15 {
			alerts = append(alerts, monAlert{"warning", i.Name, "Low persistence disk headroom (" + strconv.Itoa(int(float64(x.DiskFreeBytes)*100/float64(x.DiskTotalBytes))) + "% free)."})
		}
		for _, e := range x.Slowlog {
			if e.DurationUs > 10000 {
				alerts = append(alerts, monAlert{"info", i.Name, "Slow command " + strings.Join(e.Command, " ") + " took " + strconv.FormatInt(e.DurationUs/1000, 10) + " ms."})
				break
			}
		}
		x.Series = m.add(i.ID, monSample{now, x.OpsPerSec, x.UsedBytes, x.HitRatio, x.Clients, x.LatencyMs})
		if i.Status == "running" {
			running++
		}
		used += x.UsedBytes
		max += x.MaxBytes
		keys += x.Keys
		clients += x.Clients
		ops += x.OpsPerSec
		rows = append(rows, x)
	}
	banks, berr := s.DB.Banks(r.Context(), u.ID)
	memHealth := "healthy"
	if berr != nil {
		memHealth = "error"
		alerts = append(alerts, monAlert{"critical", "agent-memory", "Agent memory store is not answering."})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"generated_at":   now,
		"totals":         map[string]any{"instances": len(is), "running": running, "used_memory_bytes": used, "max_memory_bytes": max, "keys": keys, "connected_clients": clients, "ops_per_sec": ops},
		"instances":      rows,
		"memory_service": map[string]any{"health": memHealth, "banks": len(banks), "encrypted": s.Cfg.MemoryKey != ""},
		"alerts":         alerts,
		"hosts":          hosts,
	})
}

// monHost is one CMO host behind the user's instances, with the hypervisor
// and container the agent detected.
type monHost struct {
	Name       string          `json:"name"`
	Healthy    bool            `json:"healthy"`
	Settling   bool            `json:"settling"`
	LastStunMs int64           `json:"last_stun_ms,omitempty"`
	Platform   json.RawMessage `json:"platform,omitempty"`
	Disk       json.RawMessage `json:"disk,omitempty"`
}

// liveDetail reads INFO and SLOWLOG with the ACL credentials in the headers.
func (s *Server) liveDetail(r *http.Request, x *monRow, o rp.Options) {
	user := r.Header.Get(hdrInstUser)
	if user == "" || !(user == "default" || aclUserRe.MatchString(user)) {
		return
	}
	o.Username, o.Password = user, r.Header.Get(hdrInstPass)
	if o.Username == "default" {
		o.Username = ""
	}
	c, err := rp.Dial(r.Context(), o)
	if err != nil {
		return
	}
	defer c.Close()
	if v, err := call(c, "INFO"); err == nil {
		if txt, ok := v.(string); ok {
			all := rp.ParseInfo(txt)
			keep := map[string]string{}
			for _, k := range []string{"cmo_version", "server_name", "uptime_in_seconds", "evicted_keys", "expired_keys", "keyspace_hits", "keyspace_misses", "instantaneous_ops_per_sec", "used_memory_human", "maxmemory_human", "connected_clients", "total_commands_processed"} {
				if v, ok := all[k]; ok {
					keep[k] = v
				}
			}
			if v := all["cmo_version"]; v != "" {
				keep["engine_version"] = v
			} else if v := all["valkey_version"]; v != "" {
				keep["engine_version"] = v
			} else if v := all["redis_version"]; v != "" {
				keep["engine_version"] = v
			}
			x.Info = keep
		}
	}
	if v, err := call(c, "SLOWLOG", "GET", "20"); err == nil {
		a, _ := v.([]any)
		for _, e := range a {
			f, _ := e.([]any)
			if len(f) < 4 {
				continue
			}
			id, _ := f[0].(int64)
			at, _ := f[1].(int64)
			d, _ := f[2].(int64)
			x.Slowlog = append(x.Slowlog, slowEntry{id, at, d, asStrings(f[3])})
		}
	}
}

// grafanaDashboard returns an importable dashboard for the caller's instances
// (Prometheus with the standard Redis exporter metric names).
func (s *Server) grafanaDashboard(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	is, err := s.DB.Instances(r.Context(), u.ID)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	names := []string{}
	for _, i := range is {
		names = append(names, i.Name)
	}
	sel := strings.Join(names, "|")
	if sel == "" {
		sel = ".*"
	}
	ds := map[string]any{"type": "prometheus", "uid": "$" + "{datasource}"}
	panel := func(id, x, y int, title, expr, unit string) map[string]any {
		return map[string]any{"id": id, "type": "timeseries", "title": title, "datasource": ds,
			"gridPos":     map[string]any{"h": 8, "w": 12, "x": x, "y": y},
			"fieldConfig": map[string]any{"defaults": map[string]any{"unit": unit}, "overrides": []any{}},
			"targets":     []any{map[string]any{"refId": "A", "expr": expr, "legendFormat": "{{instance}}"}}}
	}
	f := `{instance=~"$instance"}`
	uid := u.ID
	if len(uid) > 8 {
		uid = uid[:8]
	}
	d := map[string]any{
		"title": "Cache Me Outside: my instances", "uid": "cmo-user-" + uid, "schemaVersion": 39, "version": 1, "refresh": "30s",
		"tags": []string{"cache-me-outside", "cache", "monitoring"}, "time": map[string]any{"from": "now-6h", "to": "now"},
		"templating": map[string]any{"list": []any{
			map[string]any{"name": "datasource", "type": "datasource", "query": "prometheus", "label": "Data source"},
			map[string]any{"name": "instance", "type": "custom", "query": strings.Join(names, ","), "multi": true, "includeAll": true, "current": map[string]any{"text": "All", "value": "$__all"}, "allValue": sel},
		}},
		"panels": []any{
			panel(1, 0, 0, "Operations per second", "rate(redis_commands_processed_total"+f+"[1m])", "ops"),
			panel(2, 12, 0, "Memory used", "redis_memory_used_bytes"+f, "bytes"),
			panel(3, 0, 8, "Hit ratio", "rate(redis_keyspace_hits_total"+f+"[5m]) / (rate(redis_keyspace_hits_total"+f+"[5m]) + rate(redis_keyspace_misses_total"+f+"[5m]))", "percentunit"),
			panel(4, 12, 8, "Connected clients", "redis_connected_clients"+f, "short"),
			panel(5, 0, 16, "Evicted keys", "rate(redis_evicted_keys_total"+f+"[5m])", "short"),
			panel(6, 12, 16, "Slowlog length", "redis_slowlog_length"+f, "short"),
			panel(7, 0, 24, "Persistence disk free headroom", "cmo_persistence_disk_free_bytes"+f, "bytes"),
			panel(8, 12, 24, "Persistence storage used", "cmo_persistence_dir_bytes"+f, "bytes"),
		},
	}
	w.Header().Set("Content-Disposition", `attachment; filename="cache-me-outside-grafana.json"`)
	writeJSON(w, http.StatusOK, d)
}
