package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/compat"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/resp"
)

// cmdDisk provides headless CLI access to persistence disk safety status,
// cap/headroom configuration, and local stale temp-file pruning.
const diskUsage = "usage: cmo disk status|config|prune [flags]"

func cmdDisk(ctx context.Context, args []string, e env) error {
	if len(args) == 0 {
		return errors.New(diskUsage)
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprintln(e.out, diskUsage)
		return nil
	case "status":
		return cmdDiskStatus(ctx, args[1:], e)
	case "config":
		return cmdDiskConfig(ctx, args[1:], e)
	case "prune":
		return cmdDiskPrune(args[1:], e)
	default:
		return fmt.Errorf("unknown disk subcommand %q (expected status, config, or prune)", args[0])
	}
}

type diskStatus struct {
	GuardActive     bool    `json:"guard_active"`
	GuardAction     string  `json:"guard_action"`
	GuardReason     string  `json:"guard_reason"`
	GuardTrips      int64   `json:"guard_trips"`
	RdbBlocked      int64   `json:"rdb_blocked"`
	AofBlocked      int64   `json:"aof_blocked"`
	FsTotalBytes    int64   `json:"fs_total_bytes"`
	FsFreeBytes     int64   `json:"fs_free_bytes"`
	FsUsedPct       float64 `json:"fs_used_pct"`
	PersistBytes    int64   `json:"persist_bytes"`
	RdbBytes        int64   `json:"rdb_bytes"`
	AofBytes        int64   `json:"aof_bytes"`
	TempBytes       int64   `json:"temp_bytes"`
	MinFreeBytes    int64   `json:"min_free_bytes"`
	MaxPct          int64   `json:"max_pct"`
	PersistMaxBytes int64   `json:"persist_max_bytes"`
	RdbMaxBytes     int64   `json:"rdb_max_bytes"`
	AofMaxBytes     int64   `json:"aof_max_bytes"`
	PrunedFiles     int64   `json:"pruned_files"`
	PrunedBytes     int64   `json:"pruned_bytes"`
}

func dialDiskTarget(ctx context.Context, addr, user, serverName string, useTLS, pwStdin bool, timeout time.Duration, e env) (*resp.Conn, error) {
	if addr == "" {
		return nil, errors.New("--addr is required")
	}
	pw := e.getenv(compat.PasswordEnv)
	if pwStdin {
		l, err := readLine(e.in)
		if err != nil {
			return nil, err
		}
		pw = l
	}
	var tc *tls.Config
	if useTLS {
		tc = &tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS12}
	}
	return resp.Dial(ctx, resp.Options{
		Addr: addr, Username: user, Password: pw, TLS: tc, Timeout: timeout,
	})
}

func cmdDiskStatus(ctx context.Context, args []string, e env) error {
	fs := flags("disk status", e)
	addr := fs.String("addr", "", "HOST:PORT of the Cache Me Outside server")
	useTLS := fs.Bool("tls", false, "connect with TLS")
	serverName := fs.String("server-name", "", "TLS server name")
	user := fs.String("user", "", "ACL username")
	pwStdin := fs.Bool("password-stdin", false, "read password from stdin")
	timeout := fs.Duration("timeout", 5*time.Second, "connection timeout")
	asJSON := fs.Bool("json", false, "JSON output")
	if _, err := parseInterspersed(fs, args); err != nil {
		return err
	}
	c, err := dialDiskTarget(ctx, *addr, *user, *serverName, *useTLS, *pwStdin, *timeout, e)
	if err != nil {
		return err
	}
	defer c.Close()
	v, err := c.Do("INFO", "persistence")
	if err != nil {
		return err
	}
	s, ok := v.(string)
	if !ok {
		return errors.New("unexpected INFO reply")
	}
	info := resp.ParseInfo(s)
	pi := func(k string) int64 { n, _ := strconv.ParseInt(info[k], 10, 64); return n }
	pf := func(k string) float64 { n, _ := strconv.ParseFloat(info[k], 64); return n }
	st := diskStatus{
		GuardActive:     info["cmo_disk_guard_active"] == "1",
		GuardAction:     firstNonEmpty(info["cmo_disk_guard_action"], "skip-save"),
		GuardReason:     firstNonEmpty(info["cmo_disk_guard_reason"], "none"),
		GuardTrips:      pi("cmo_disk_guard_trips"),
		RdbBlocked:      pi("cmo_disk_rdb_blocked"),
		AofBlocked:      pi("cmo_disk_aof_blocked"),
		FsTotalBytes:    pi("cmo_disk_fs_total_bytes"),
		FsFreeBytes:     pi("cmo_disk_fs_free_bytes"),
		FsUsedPct:       pf("cmo_disk_fs_used_pct"),
		PersistBytes:    pi("cmo_disk_persist_bytes"),
		RdbBytes:        pi("cmo_disk_rdb_bytes"),
		AofBytes:        pi("cmo_disk_aof_bytes"),
		TempBytes:       pi("cmo_disk_temp_bytes"),
		MinFreeBytes:    pi("cmo_disk_min_free_bytes"),
		MaxPct:          pi("cmo_disk_max_pct"),
		PersistMaxBytes: pi("cmo_disk_persist_max_bytes"),
		RdbMaxBytes:     pi("cmo_disk_rdb_max_bytes"),
		AofMaxBytes:     pi("cmo_disk_aof_max_bytes"),
		PrunedFiles:     pi("cmo_disk_pruned_files"),
		PrunedBytes:     pi("cmo_disk_pruned_bytes"),
	}
	if *asJSON {
		return printJSON(e.out, st)
	}
	tw := tabwriter.NewWriter(e.out, 0, 2, 2, ' ', 0)
	state := "safe"
	if st.GuardActive {
		state = "GUARDED (" + st.GuardReason + ")"
	}
	fmt.Fprintf(tw, "guard:	%s (action: %s, trips: %d, rdb_blocked: %d, aof_blocked: %d)\n",
		state, st.GuardAction, st.GuardTrips, st.RdbBlocked, st.AofBlocked)
	fmt.Fprintf(tw, "filesystem:	%d free / %d total bytes (%.2f%% used)\n", st.FsFreeBytes, st.FsTotalBytes, st.FsUsedPct)
	fmt.Fprintf(tw, "persistence:	%d bytes total (rdb: %d, aof: %d, temp: %d)\n", st.PersistBytes, st.RdbBytes, st.AofBytes, st.TempBytes)
	fmt.Fprintf(tw, "limits:	min-free=%d max-pct=%d%% persist-max=%d rdb-max=%d aof-max=%d\n",
		st.MinFreeBytes, st.MaxPct, st.PersistMaxBytes, st.RdbMaxBytes, st.AofMaxBytes)
	fmt.Fprintf(tw, "auto-prune:	%d files (%d bytes)\n", st.PrunedFiles, st.PrunedBytes)
	return tw.Flush()
}

func cmdDiskConfig(ctx context.Context, args []string, e env) error {
	fs := flags("disk config", e)
	addr := fs.String("addr", "", "HOST:PORT of the Cache Me Outside server")
	useTLS := fs.Bool("tls", false, "connect with TLS")
	serverName := fs.String("server-name", "", "TLS server name")
	user := fs.String("user", "", "ACL username")
	pwStdin := fs.Bool("password-stdin", false, "read password from stdin")
	timeout := fs.Duration("timeout", 5*time.Second, "connection timeout")
	minFree := fs.String("min-free", "", "set cmo-disk-min-free (bytes, e.g. 1gb or 0)")
	maxPct := fs.String("max-pct", "", "set cmo-disk-max-pct (0-99)")
	action := fs.String("action", "", "set cmo-disk-guard-action (skip-save or stop-writes)")
	persistMax := fs.String("persist-max", "", "set cmo-persist-max-bytes (bytes or 0)")
	rdbMax := fs.String("rdb-max", "", "set cmo-rdb-max-bytes (bytes or 0)")
	aofMax := fs.String("aof-max", "", "set cmo-aof-max-bytes (bytes or 0)")
	autoPrune := fs.String("auto-prune", "", "set cmo-disk-auto-prune (yes or no)")
	asJSON := fs.Bool("json", false, "JSON output")
	if _, err := parseInterspersed(fs, args); err != nil {
		return err
	}
	c, err := dialDiskTarget(ctx, *addr, *user, *serverName, *useTLS, *pwStdin, *timeout, e)
	if err != nil {
		return err
	}
	defer c.Close()

	updates := [][2]string{}
	add := func(k, v string) {
		if v != "" {
			updates = append(updates, [2]string{k, v})
		}
	}
	add("cmo-disk-min-free", *minFree)
	add("cmo-disk-max-pct", *maxPct)
	add("cmo-disk-guard-action", *action)
	add("cmo-persist-max-bytes", *persistMax)
	add("cmo-rdb-max-bytes", *rdbMax)
	add("cmo-aof-max-bytes", *aofMax)
	add("cmo-disk-auto-prune", *autoPrune)

	applied := map[string]string{}
	for _, kv := range updates {
		if _, err := c.Do("CONFIG", "SET", kv[0], kv[1]); err != nil {
			return fmt.Errorf("CONFIG SET %s: %w", kv[0], err)
		}
		applied[kv[0]] = kv[1]
	}
	if len(updates) == 0 {
		for _, k := range []string{"cmo-disk-min-free", "cmo-disk-max-pct", "cmo-disk-guard-action", "cmo-persist-max-bytes", "cmo-rdb-max-bytes", "cmo-aof-max-bytes", "cmo-disk-auto-prune"} {
			v, err := c.Do("CONFIG", "GET", k)
			if err == nil {
				if arr, ok := v.([]any); ok && len(arr) >= 2 {
					if val, ok := arr[1].(string); ok {
						applied[k] = val
					}
				}
			}
		}
	}
	if *asJSON {
		return printJSON(e.out, applied)
	}
	tw := tabwriter.NewWriter(e.out, 0, 2, 2, ' ', 0)
	for _, k := range []string{"cmo-disk-min-free", "cmo-disk-max-pct", "cmo-disk-guard-action", "cmo-persist-max-bytes", "cmo-rdb-max-bytes", "cmo-aof-max-bytes", "cmo-disk-auto-prune"} {
		if v, ok := applied[k]; ok {
			fmt.Fprintf(tw, "%s\t%s\n", k, v)
		}
	}
	return tw.Flush()
}

func isPrunableTemp(name string) bool {
	if strings.HasPrefix(name, "temp-") && strings.HasSuffix(name, ".rdb") {
		return true
	}
	if strings.HasPrefix(name, "temp-rewriteaof-") && strings.HasSuffix(name, ".aof") {
		return true
	}
	if strings.HasPrefix(name, "cmo-") && strings.HasSuffix(name, ".rdb.partial") {
		return true
	}
	return false
}

func cmdDiskPrune(args []string, e env) error {
	fs := flags("disk prune", e)
	dir := fs.String("dir", "", "persistence or backup directory to prune")
	dryRun := fs.Bool("dry-run", false, "list files that would be removed without deleting them")
	asJSON := fs.Bool("json", false, "JSON output")
	if _, err := parseInterspersed(fs, args); err != nil {
		return err
	}
	if *dir == "" {
		return errors.New("--dir is required")
	}
	entries, err := os.ReadDir(*dir)
	if err != nil {
		return err
	}
	var removed []string
	var bytes int64
	for _, ent := range entries {
		if ent.IsDir() || !isPrunableTemp(ent.Name()) {
			continue
		}
		info, err := ent.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		p := filepath.Join(*dir, ent.Name())
		if !*dryRun {
			if err := os.Remove(p); err != nil {
				return err
			}
		}
		removed = append(removed, ent.Name())
		bytes += info.Size()
	}
	res := map[string]any{"dir": *dir, "dry_run": *dryRun, "pruned_files": len(removed), "pruned_bytes": bytes, "files": removed}
	if *asJSON {
		return printJSON(e.out, res)
	}
	verb := "pruned"
	if *dryRun {
		verb = "would prune"
	}
	fmt.Fprintf(e.out, "%s %d stale temp file(s) (%d bytes) in %s\n", verb, len(removed), bytes, *dir)
	return nil
}
