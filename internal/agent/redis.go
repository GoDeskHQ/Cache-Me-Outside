package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/resp"
)

// Target is how the agent reaches one local instance.
type Target struct {
	Addr         string   `json:"addr"`
	Username     string   `json:"username"`
	PasswordFile string   `json:"password_file"`
	StartCmd     []string `json:"start_cmd"` // argv, run without a shell
	StopCmd      []string `json:"stop_cmd"`
}

// RedisProvider manages Redis-compatible instances listed in a targets file
// (instance id -> Target). Start/stop run the configured argv; settings are
// applied with CONFIG SET.
type RedisProvider struct {
	Targets map[string]Target
	Exec    func(ctx context.Context, argv []string) error
	// SnapshotWait bounds how long Snapshot waits for BGSAVE (default 30s).
	SnapshotWait time.Duration
}

func LoadTargets(path string) (map[string]Target, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var t map[string]Target
	return t, json.Unmarshal(b, &t)
}

func (p *RedisProvider) Hosts(id string) bool { _, ok := p.Targets[id]; return ok }

func (p *RedisProvider) run(ctx context.Context, argv []string) error {
	if len(argv) == 0 {
		return nil
	}
	if p.Exec != nil {
		return p.Exec(ctx, argv)
	}
	return exec.CommandContext(ctx, argv[0], argv[1:]...).Run()
}

func (p *RedisProvider) dial(ctx context.Context, t Target) (*resp.Conn, error) {
	pw := ""
	if t.PasswordFile != "" {
		b, err := os.ReadFile(t.PasswordFile)
		if err != nil {
			return nil, err
		}
		pw = strings.TrimSpace(string(b))
	}
	return resp.Dial(ctx, resp.Options{Addr: t.Addr, Username: t.Username, Password: pw, Timeout: 5 * time.Second})
}

var allowedSettings = map[string]bool{
	"maxclients": true, "timeout": true, "notify-keyspace-events": true, "hz": true,
	"cmo-disk-min-free": true, "cmo-disk-max-pct": true, "cmo-disk-guard-action": true,
	"cmo-persist-max-bytes": true, "cmo-rdb-max-bytes": true, "cmo-aof-max-bytes": true,
	"cmo-disk-auto-prune": true,
}

func (p *RedisProvider) Apply(ctx context.Context, d Desired) error {
	t := p.Targets[d.ID]
	if d.Status == "stopped" {
		return p.run(ctx, t.StopCmd)
	}
	if err := p.run(ctx, t.StartCmd); err != nil {
		return fmt.Errorf("start: %w", err)
	}
	c, err := p.dial(ctx, t)
	if err != nil {
		return err
	}
	defer c.Close()
	sets := [][2]string{{"maxmemory", strconv.Itoa(d.MemoryMB) + "mb"}, {"maxmemory-policy", d.EvictionPolicy}}
	var extra map[string]string
	_ = json.Unmarshal([]byte(d.ConfigJSON), &extra)
	for k, v := range extra {
		if allowedSettings[k] {
			sets = append(sets, [2]string{k, v})
		}
	}
	for _, kv := range sets {
		if _, err := c.Do("CONFIG", "SET", kv[0], kv[1]); err != nil {
			return fmt.Errorf("CONFIG SET %s: %w", kv[0], err)
		}
	}
	return nil
}

func (p *RedisProvider) Observe(ctx context.Context, d Desired) (Observed, error) {
	if d.Status == "stopped" {
		return Observed{Status: "stopped"}, nil
	}
	c, err := p.dial(ctx, p.Targets[d.ID])
	if err != nil {
		return Observed{}, err
	}
	defer c.Close()
	v, err := c.Do("INFO")
	if err != nil {
		return Observed{}, err
	}
	s, ok := v.(string)
	if !ok {
		return Observed{}, errors.New("unexpected INFO reply")
	}
	return FromInfo(resp.ParseInfo(s)), nil
}

// Snapshot starts BGSAVE and waits briefly for it to finish. "started" means
// the engine accepted the save but it was still running when we stopped
// waiting; the next request will report the outcome honestly.
func (p *RedisProvider) Snapshot(ctx context.Context, d Desired) (string, string) {
	c, err := p.dial(ctx, p.Targets[d.ID])
	if err != nil {
		return "failed", "could not connect to the instance"
	}
	defer c.Close()
	if v, err := c.Do("BGSAVE"); err != nil {
		if strings.Contains(err.Error(), "in progress") {
			return "started", "a background save was already in progress"
		}
		return "failed", clipDetail(err.Error())
	} else if e, ok := v.(resp.Error); ok {
		return "failed", clipDetail(string(e))
	}
	deadline := time.Now().Add(p.snapshotWait())
	for {
		v, err := c.Do("INFO", "persistence")
		s, _ := v.(string)
		if err != nil || s == "" {
			return "started", "background save accepted"
		}
		info := resp.ParseInfo(s)
		if info["rdb_bgsave_in_progress"] == "0" {
			if info["rdb_last_bgsave_status"] == "ok" {
				return "completed", "background save finished"
			}
			return "failed", "background save reported " + clipDetail(info["rdb_last_bgsave_status"])
		}
		if time.Now().After(deadline) {
			return "started", "background save accepted and still running"
		}
		select {
		case <-ctx.Done():
			return "started", "background save accepted"
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (p *RedisProvider) snapshotWait() time.Duration {
	if p.SnapshotWait > 0 {
		return p.SnapshotWait
	}
	return 30 * time.Second
}

func clipDetail(s string) string {
	if len(s) > 200 {
		return s[:200]
	}
	return s
}

// FromInfo maps INFO fields to an observation.
func FromInfo(info map[string]string) Observed {
	i := func(k string) int64 { n, _ := strconv.ParseInt(info[k], 10, 64); return n }
	f := func(k string) float64 { n, _ := strconv.ParseFloat(info[k], 64); return n }
	o := Observed{
		Status: "running", UsedMemoryBytes: i("used_memory"), MaxMemoryBytes: i("maxmemory"),
		ConnectedClients: i("connected_clients"), OpsPerSec: f("instantaneous_ops_per_sec"),
		DiskFreeBytes: i("cmo_disk_fs_free_bytes"), DiskTotalBytes: i("cmo_disk_fs_total_bytes"),
		PersistBytes: i("cmo_disk_persist_bytes"), PersistMaxBytes: i("cmo_disk_persist_max_bytes"),
		DiskGuardActive: info["cmo_disk_guard_active"] == "1",
		DiskGuardTrips:  i("cmo_disk_guard_trips"), DiskPrunedFiles: i("cmo_disk_pruned_files"),
	}
	if r := info["cmo_disk_guard_reason"]; r != "" && r != "none" {
		o.DiskGuardReason = r
	}
	if hits, misses := f("keyspace_hits"), f("keyspace_misses"); hits+misses > 0 {
		o.HitRatio = hits / (hits + misses)
	}
	for k, v := range info { // db0:keys=12,expires=0,avg_ttl=0
		if strings.HasPrefix(k, "db") {
			for _, part := range strings.Split(v, ",") {
				if n, ok := strings.CutPrefix(part, "keys="); ok {
					x, _ := strconv.ParseInt(n, 10, 64)
					o.Keys += x
				}
			}
		}
	}
	return o
}
