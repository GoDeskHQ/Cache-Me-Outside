// Package agent is the node agent: it heartbeats to cmod, reconciles the
// desired state of the instances it hosts, reports live health and metrics,
// and hands each instance its encryption-at-rest configuration.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/platform"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Desired mirrors cmod's GET /api/nodes/desired items.
type Desired struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Status             string `json:"status"`
	MemoryMB           int    `json:"memory_mb"`
	EvictionPolicy     string `json:"eviction_policy"`
	ConfigJSON         string `json:"config_json"`
	EncryptionProvider string `json:"encryption_provider"`
	EncryptionKeyRef   string `json:"encryption_key_ref"`
}

// Observed mirrors cmod's POST /api/nodes/report items.
type Observed struct {
	InstanceID       string  `json:"instance_id"`
	Status           string  `json:"status"`
	UsedMemoryBytes  int64   `json:"used_memory_bytes"`
	MaxMemoryBytes   int64   `json:"max_memory_bytes"`
	Keys             int64   `json:"keys"`
	OpsPerSec        float64 `json:"ops_per_sec"`
	HitRatio         float64 `json:"hit_ratio"`
	ConnectedClients int64   `json:"connected_clients"`
	DiskFreeBytes    int64   `json:"disk_free_bytes,omitempty"`
	DiskTotalBytes   int64   `json:"disk_total_bytes,omitempty"`
	PersistBytes     int64   `json:"persist_bytes,omitempty"`
	PersistMaxBytes  int64   `json:"persist_max_bytes,omitempty"`
	DiskGuardActive  bool    `json:"disk_guard_active,omitempty"`
	DiskGuardReason  string  `json:"disk_guard_reason,omitempty"`
	DiskGuardTrips   int64   `json:"disk_guard_trips,omitempty"`
	DiskPrunedFiles  int64   `json:"disk_pruned_files,omitempty"`
}

// Provider runs instances on this node.
type Provider interface {
	// Hosts reports whether this node runs the instance.
	Hosts(id string) bool
	// Apply makes the instance match the desired state (start/stop, memory,
	// eviction policy, safe settings).
	Apply(ctx context.Context, d Desired) error
	// Observe reads live state and metrics.
	Observe(ctx context.Context, d Desired) (Observed, error)
}

// Snapshotter is implemented by providers that can save a point-in-time
// snapshot. It returns "started", "completed" or "failed" and a short detail.
type Snapshotter interface {
	Snapshot(ctx context.Context, d Desired) (status, detail string)
}

// SnapshotRequest is a pending snapshot from cmod.
type SnapshotRequest struct {
	ID         string `json:"id"`
	InstanceID string `json:"instance_id"`
}

type Config struct {
	ServerURL        string // cmod base URL (https in production)
	NodeToken        string
	NodeName         string
	Version          string
	Interval         time.Duration
	StateDir         string // per-instance runtime config (encryption) goes here, 0600
	EncryptoglyphURL string
}

type Agent struct {
	Cfg  Config
	Prov Provider
	HTTP *http.Client
	Log  *slog.Logger
	// Platform is this host as detected at start (hypervisor, container,
	// memory limits, tuning advice); sent with every heartbeat.
	Platform *platform.Info
	// Guard notices live-migration and pause stuns so cmod can hold alarms.
	Guard *platform.StunGuard
}

func (a *Agent) client() *http.Client {
	if a.HTTP != nil {
		return a.HTTP
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (a *Agent) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(a.Cfg.ServerURL, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.Cfg.NodeToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s: HTTP %d", method, path, resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out)
	}
	return nil
}

// Result summarises one reconcile pass.
type Result struct {
	Hosted, Applied, Failed int
	Healthy                 bool
}

// Once runs one pass: fetch desired state, write encryption config, apply,
// observe, report, heartbeat.
func (a *Agent) Once(ctx context.Context) (Result, error) {
	var res Result
	var desired struct {
		Instances []Desired         `json:"instances"`
		Snapshots []SnapshotRequest `json:"snapshots"`
	}
	if err := a.call(ctx, http.MethodGet, "/api/nodes/desired", nil, &desired); err != nil {
		_ = a.heartbeat(ctx, false)
		return res, err
	}
	report := []Observed{}
	for _, d := range desired.Instances {
		if !a.Prov.Hosts(d.ID) {
			continue
		}
		res.Hosted++
		if err := a.writeRuntime(d); err != nil {
			a.Log.Error("runtime config", "instance", d.ID, "err", err)
		}
		if err := a.Prov.Apply(ctx, d); err != nil {
			res.Failed++
			a.Log.Warn("apply failed", "instance", d.ID, "err", err)
			report = append(report, Observed{InstanceID: d.ID, Status: "error"})
			continue
		}
		res.Applied++
		o, err := a.Prov.Observe(ctx, d)
		if err != nil {
			res.Failed++
			o = Observed{Status: "error"}
		}
		o.InstanceID = d.ID
		report = append(report, o)
	}
	a.snapshots(ctx, desired.Instances, desired.Snapshots)
	if len(report) > 0 {
		if err := a.call(ctx, http.MethodPost, "/api/nodes/report", map[string]any{"node": a.Cfg.NodeName, "instances": report}, nil); err != nil {
			a.Log.Warn("report failed", "err", err)
		}
	}
	res.Healthy = res.Failed == 0
	return res, a.heartbeat(ctx, res.Healthy)
}

// snapshots acts on pending snapshot requests for instances this node hosts.
func (a *Agent) snapshots(ctx context.Context, ds []Desired, reqs []SnapshotRequest) {
	sp, ok := a.Prov.(Snapshotter)
	if !ok || len(reqs) == 0 {
		return
	}
	byID := map[string]Desired{}
	for _, d := range ds {
		byID[d.ID] = d
	}
	for _, rq := range reqs {
		d, ok := byID[rq.InstanceID]
		if !ok || !a.Prov.Hosts(d.ID) || !idRe.MatchString(rq.ID) {
			continue
		}
		status, detail := "failed", "instance is stopped"
		if d.Status != "stopped" {
			status, detail = sp.Snapshot(ctx, d)
		}
		body := map[string]any{"node": a.Cfg.NodeName, "status": status, "detail": detail}
		if err := a.call(ctx, http.MethodPost, "/api/nodes/snapshots/"+rq.ID, body, nil); err != nil {
			a.Log.Warn("snapshot report failed", "snapshot", rq.ID, "err", err)
		}
	}
}

var idRe = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")

func (a *Agent) heartbeat(ctx context.Context, healthy bool) error {
	body := map[string]any{"name": a.Cfg.NodeName, "version": a.Cfg.Version, "healthy": healthy}
	if a.Platform != nil {
		body["platform"] = a.Platform
	}
	if d := StatDisk(a.Cfg.StateDir); d != nil {
		body["disk"] = d
	}
	if a.Guard != nil {
		d, _, n := a.Guard.Last()
		body["settling"] = a.Guard.Settling()
		if n > 0 {
			body["last_stun_ms"] = d.Milliseconds()
		}
	}
	return a.call(ctx, http.MethodPost, "/api/nodes/heartbeat", body, nil)
}

// RuntimeConfig is written per instance for the instance's encryption sidecar.
// It holds the key reference and service URL, never key material.
type RuntimeConfig struct {
	InstanceID         string `json:"instance_id"`
	EncryptionProvider string `json:"encryption_provider"`
	EncryptionKeyRef   string `json:"encryption_key_ref,omitempty"`
	EncryptoglyphURL   string `json:"encryptoglyph_url,omitempty"`
}

func (a *Agent) writeRuntime(d Desired) error {
	if a.Cfg.StateDir == "" {
		return nil
	}
	if err := os.MkdirAll(a.Cfg.StateDir, 0o700); err != nil {
		return err
	}
	rc := RuntimeConfig{InstanceID: d.ID, EncryptionProvider: d.EncryptionProvider}
	if d.EncryptionKeyRef != "" {
		rc.EncryptionKeyRef, rc.EncryptoglyphURL = d.EncryptionKeyRef, a.Cfg.EncryptoglyphURL
	}
	b, _ := json.MarshalIndent(rc, "", "  ")
	if strings.ContainsAny(d.ID, "/\\.") {
		return errors.New("bad instance id")
	}
	tmp := filepath.Join(a.Cfg.StateDir, "."+d.ID+".tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(a.Cfg.StateDir, d.ID+".json"))
}

// Run loops until ctx is cancelled, backing off on errors.
func (a *Agent) Run(ctx context.Context) error {
	iv := a.Cfg.Interval
	if iv <= 0 {
		iv = 15 * time.Second
	}
	wait := time.Duration(0)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		r, err := a.Once(ctx)
		if err != nil {
			a.Log.Warn("reconcile failed", "err", err)
			wait = min(max(wait*2, iv), 5*time.Minute)
			continue
		}
		a.Log.Info("reconciled", "hosted", r.Hosted, "applied", r.Applied, "failed", r.Failed)
		if err := markHealthy(a.Cfg.StateDir); err != nil {
			a.Log.Warn("health marker", "err", err)
		}
		wait = iv
	}
}

const healthFile = ".healthy"

func markHealthy(dir string) error {
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, healthFile), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600)
}

// Healthy reports whether a reconcile cycle succeeded within maxAge; it backs
// the container health check ("cmo-agent healthcheck").
func Healthy(dir string, maxAge time.Duration) error {
	st, err := os.Stat(filepath.Join(dir, healthFile))
	if err != nil {
		return errors.New("no successful reconcile yet")
	}
	if age := time.Since(st.ModTime()); age > maxAge {
		return fmt.Errorf("last successful reconcile %s ago", age.Round(time.Second))
	}
	return nil
}
