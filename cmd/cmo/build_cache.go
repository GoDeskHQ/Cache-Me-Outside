package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmo/client"
)

type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ",") }
func (s *stringSliceFlag) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			*s = append(*s, part)
		}
	}
	return nil
}

// buildCacheClient resolves headless CI credentials from --server/--token or
// CMO_SERVER/CMO_TOKEN first, falling back to saved 'cmo login' credentials.
func buildCacheClient(e env, serverFlag, tokenFlag string) (*client.Client, error) {
	srv := strings.TrimSpace(serverFlag)
	if srv == "" {
		srv = strings.TrimSpace(e.getenv("CMO_SERVER"))
	}
	tok := strings.TrimSpace(tokenFlag)
	if tok == "" {
		tok = strings.TrimSpace(e.getenv("CMO_TOKEN"))
	}
	if srv != "" && tok != "" {
		checked, err := client.CheckServer(srv)
		if err != nil {
			return nil, err
		}
		return &client.Client{Server: checked, Token: tok}, nil
	}
	c, _, err := authed(e)
	if err != nil {
		if srv != "" || tok != "" {
			return nil, errors.New("both CMO_SERVER (--server) and CMO_TOKEN (--token) are required for headless auth")
		}
		return nil, err
	}
	if srv != "" {
		checked, err := client.CheckServer(srv)
		if err != nil {
			return nil, err
		}
		c.Server = checked
	}
	if tok != "" {
		c.Token = tok
	}
	return c, nil
}

func escapeCacheKeyPath(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func cmdBuildCache(ctx context.Context, args []string, e env) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(e.out, "usage: cmo build-cache <put|get|list|lease|release|evict> [args]")
		return nil
	}
	switch args[0] {
	case "put":
		return cmdBuildCachePut(ctx, args[1:], e)
	case "get":
		return cmdBuildCacheGet(ctx, args[1:], e)
	case "list", "ls":
		return cmdBuildCacheList(ctx, args[1:], e)
	case "lease":
		return cmdBuildCacheLease(ctx, args[1:], e)
	case "release":
		return cmdBuildCacheRelease(ctx, args[1:], e)
	case "evict":
		return cmdBuildCacheEvict(ctx, args[1:], e)
	default:
		return fmt.Errorf("unknown build-cache subcommand %q (expected put|get|list|lease|release|evict)", args[0])
	}
}

func cmdBuildCachePut(ctx context.Context, args []string, e env) error {
	fs := flags("build-cache put", e)
	srv := fs.String("server", "", "cmod URL (defaults to CMO_SERVER)")
	tok := fs.String("token", "", "API bearer token (defaults to CMO_TOKEN)")
	digest := fs.String("digest", "", "artifact digest (sha256:... or hex)")
	size := fs.Int64("size", 0, "artifact size in bytes")
	runner := fs.String("runner", "", "RailYard runner ID")
	machine := fs.String("machine", "", "host machine ID")
	tier := fs.String("tier", "disk", "storage tier: memory|disk|remote")
	uri := fs.String("uri", "", "artifact storage URI")
	ttl := fs.Int64("ttl", 0, "entry TTL in seconds (0 = no expiry)")
	asJSON := fs.Bool("json", false, "JSON output")
	var tags stringSliceFlag
	fs.Var(&tags, "tag", "artifact tag (repeatable or comma-separated)")

	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 2 {
		return errors.New("usage: cmo build-cache put NAMESPACE KEY --digest SHA256 --size BYTES [flags]")
	}
	if *digest == "" {
		return errors.New("--digest is required")
	}
	c, err := buildCacheClient(e, *srv, *tok)
	if err != nil {
		return err
	}
	body := map[string]any{
		"digest":       *digest,
		"size_bytes":   *size,
		"runner_id":    *runner,
		"machine_id":   *machine,
		"storage_tier": *tier,
		"storage_uri":  *uri,
		"tags":         []string(tags),
		"ttl_seconds":  *ttl,
	}
	path := "/api/build-cache/entries/" + url.PathEscape(pos[0]) + "/" + escapeCacheKeyPath(pos[1])
	var res map[string]any
	if err := c.Do(ctx, "PUT", path, body, &res); err != nil {
		return err
	}
	if *asJSON {
		return printJSON(e.out, res)
	}
	fmt.Fprintf(e.out, "Indexed %s/%s (%s, %d bytes, tier=%s)\n", pos[0], pos[1], *digest, *size, *tier)
	return nil
}

func cmdBuildCacheGet(ctx context.Context, args []string, e env) error {
	fs := flags("build-cache get", e)
	srv := fs.String("server", "", "cmod URL (defaults to CMO_SERVER)")
	tok := fs.String("token", "", "API bearer token (defaults to CMO_TOKEN)")
	runner := fs.String("runner", "", "requesting runner ID for locality hint")
	machine := fs.String("machine", "", "requesting machine ID for locality hint")
	asJSON := fs.Bool("json", false, "JSON output")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 2 {
		return errors.New("usage: cmo build-cache get NAMESPACE KEY [--runner R] [--machine M] [--json]")
	}
	c, err := buildCacheClient(e, *srv, *tok)
	if err != nil {
		return err
	}
	q := url.Values{}
	if *runner != "" {
		q.Set("runner_id", *runner)
	}
	if *machine != "" {
		q.Set("machine_id", *machine)
	}
	path := "/api/build-cache/entries/" + url.PathEscape(pos[0]) + "/" + escapeCacheKeyPath(pos[1])
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var res struct {
		Entry struct {
			Namespace   string `json:"namespace"`
			Key         string `json:"key"`
			Digest      string `json:"digest"`
			SizeBytes   int64  `json:"size_bytes"`
			StorageTier string `json:"storage_tier"`
			StorageURI  string `json:"storage_uri"`
			HitCount    int64  `json:"hit_count"`
		} `json:"entry"`
		Leased   bool `json:"leased"`
		Locality struct {
			Hint      string `json:"hint"`
			RunnerID  string `json:"runner_id"`
			MachineID string `json:"machine_id"`
		} `json:"locality"`
	}
	if err := c.Do(ctx, "GET", path, nil, &res); err != nil {
		return err
	}
	if *asJSON {
		return printJSON(e.out, res)
	}
	fmt.Fprintf(e.out, "%s/%s\tdigest=%s\tsize=%d\thits=%d\ttier=%s\tlocality=%s\tleased=%v\n",
		res.Entry.Namespace, res.Entry.Key, res.Entry.Digest, res.Entry.SizeBytes,
		res.Entry.HitCount, res.Entry.StorageTier, res.Locality.Hint, res.Leased)
	return nil
}

func cmdBuildCacheList(ctx context.Context, args []string, e env) error {
	fs := flags("build-cache list", e)
	srv := fs.String("server", "", "cmod URL (defaults to CMO_SERVER)")
	tok := fs.String("token", "", "API bearer token (defaults to CMO_TOKEN)")
	ns := fs.String("namespace", "", "filter by namespace")
	prefix := fs.String("prefix", "", "filter by key prefix")
	tier := fs.String("tier", "", "filter by storage tier (memory|disk|remote)")
	limit := fs.Int("limit", 0, "max entries to return")
	asJSON := fs.Bool("json", false, "JSON output")
	if _, err := parseInterspersed(fs, args); err != nil {
		return err
	}
	c, err := buildCacheClient(e, *srv, *tok)
	if err != nil {
		return err
	}
	q := url.Values{}
	if *ns != "" {
		q.Set("namespace", *ns)
	}
	if *prefix != "" {
		q.Set("prefix", *prefix)
	}
	if *tier != "" {
		q.Set("tier", *tier)
	}
	if *limit > 0 {
		q.Set("limit", strconv.Itoa(*limit))
	}
	path := "/api/build-cache/entries"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var res struct {
		Entries []struct {
			Entry struct {
				Namespace   string `json:"namespace"`
				Key         string `json:"key"`
				Digest      string `json:"digest"`
				SizeBytes   int64  `json:"size_bytes"`
				StorageTier string `json:"storage_tier"`
				HitCount    int64  `json:"hit_count"`
			} `json:"entry"`
			Leased bool `json:"leased"`
		} `json:"entries"`
		Count int `json:"count"`
	}
	if err := c.Do(ctx, "GET", path, nil, &res); err != nil {
		return err
	}
	if *asJSON {
		return printJSON(e.out, res)
	}
	tw := tabwriter.NewWriter(e.out, 2, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAMESPACE\tKEY\tTIER\tSIZE\tHITS\tLEASED\tDIGEST")
	for _, it := range res.Entries {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%v\t%s\n",
			it.Entry.Namespace, it.Entry.Key, it.Entry.StorageTier,
			it.Entry.SizeBytes, it.Entry.HitCount, it.Leased, it.Entry.Digest)
	}
	return tw.Flush()
}

func cmdBuildCacheLease(ctx context.Context, args []string, e env) error {
	fs := flags("build-cache lease", e)
	srv := fs.String("server", "", "cmod URL (defaults to CMO_SERVER)")
	tok := fs.String("token", "", "API bearer token (defaults to CMO_TOKEN)")
	runner := fs.String("runner", "", "runner ID acquiring the lease")
	machine := fs.String("machine", "", "host machine ID")
	purpose := fs.String("purpose", "build", "lease purpose: build|write|evict")
	ttl := fs.Int64("ttl", 300, "lease TTL in seconds (1-3600)")
	asJSON := fs.Bool("json", false, "JSON output")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 2 {
		return errors.New("usage: cmo build-cache lease NAMESPACE KEY --runner ID [--machine M] [--ttl SEC] [--json]")
	}
	if *runner == "" {
		return errors.New("--runner is required")
	}
	c, err := buildCacheClient(e, *srv, *tok)
	if err != nil {
		return err
	}
	body := map[string]any{
		"namespace":   pos[0],
		"key":         pos[1],
		"runner_id":   *runner,
		"machine_id":  *machine,
		"purpose":     *purpose,
		"ttl_seconds": *ttl,
	}
	var res struct {
		Lease struct {
			ID        string `json:"id"`
			Namespace string `json:"namespace"`
			Key       string `json:"key"`
			RunnerID  string `json:"runner_id"`
			ExpiresAt int64  `json:"expires_at"`
		} `json:"lease"`
		Renewed bool `json:"renewed"`
	}
	if err := c.Do(ctx, "POST", "/api/build-cache/leases", body, &res); err != nil {
		return err
	}
	if *asJSON {
		return printJSON(e.out, res)
	}
	verb := "Acquired"
	if res.Renewed {
		verb = "Renewed"
	}
	fmt.Fprintf(e.out, "%s lease %s for %s/%s (runner=%s, expires_at=%d)\n",
		verb, res.Lease.ID, res.Lease.Namespace, res.Lease.Key, res.Lease.RunnerID, res.Lease.ExpiresAt)
	return nil
}

func cmdBuildCacheRelease(ctx context.Context, args []string, e env) error {
	fs := flags("build-cache release", e)
	srv := fs.String("server", "", "cmod URL (defaults to CMO_SERVER)")
	tok := fs.String("token", "", "API bearer token (defaults to CMO_TOKEN)")
	runner := fs.String("runner", "", "optional runner ID check")
	asJSON := fs.Bool("json", false, "JSON output")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 1 {
		return errors.New("usage: cmo build-cache release LEASE_ID [--runner ID] [--json]")
	}
	c, err := buildCacheClient(e, *srv, *tok)
	if err != nil {
		return err
	}
	path := "/api/build-cache/leases/" + url.PathEscape(pos[0])
	if *runner != "" {
		path += "?runner_id=" + url.QueryEscape(*runner)
	}
	var res map[string]any
	if err := c.Do(ctx, "DELETE", path, nil, &res); err != nil {
		return err
	}
	if *asJSON {
		return printJSON(e.out, res)
	}
	fmt.Fprintf(e.out, "Released lease %s\n", pos[0])
	return nil
}

func cmdBuildCacheEvict(ctx context.Context, args []string, e env) error {
	fs := flags("build-cache evict", e)
	srv := fs.String("server", "", "cmod URL (defaults to CMO_SERVER)")
	tok := fs.String("token", "", "API bearer token (defaults to CMO_TOKEN)")
	ns := fs.String("namespace", "", "restrict eviction to namespace")
	tier := fs.String("tier", "", "restrict eviction to storage tier")
	maxBytes := fs.Int64("max-bytes", -1, "target maximum total bytes to retain (>= 0)")
	olderThan := fs.Int64("older-than", 0, "evict entries not accessed in this many seconds")
	dryRun := fs.Bool("dry-run", false, "preview eviction manifest without deleting entries")
	asJSON := fs.Bool("json", false, "JSON output")
	if _, err := parseInterspersed(fs, args); err != nil {
		return err
	}
	c, err := buildCacheClient(e, *srv, *tok)
	if err != nil {
		return err
	}
	body := map[string]any{
		"namespace":          *ns,
		"tier":               *tier,
		"older_than_seconds": *olderThan,
		"dry_run":            *dryRun,
	}
	if *maxBytes >= 0 {
		body["max_bytes"] = *maxBytes
	}
	var res struct {
		DryRun         bool  `json:"dry_run"`
		EvictedCount   int   `json:"evicted_count"`
		FreedBytes     int64 `json:"freed_bytes"`
		RemainingCount int   `json:"remaining_count"`
		RemainingBytes int64 `json:"remaining_bytes"`
		SkippedLeased  int   `json:"skipped_leased"`
		Manifest       []struct {
			Namespace   string `json:"namespace"`
			Key         string `json:"key"`
			StorageTier string `json:"storage_tier"`
			StorageURI  string `json:"storage_uri"`
			RunnerID    string `json:"runner_id"`
			SizeBytes   int64  `json:"size_bytes"`
			Reason      string `json:"reason"`
		} `json:"manifest"`
	}
	if err := c.Do(ctx, "POST", "/api/build-cache/evict", body, &res); err != nil {
		return err
	}
	if *asJSON {
		return printJSON(e.out, res)
	}
	mode := "Evicted"
	if res.DryRun {
		mode = "Would evict (dry-run)"
	}
	fmt.Fprintf(e.out, "%s %d entries (%d bytes freed, %d remaining / %d bytes, %d skipped due to active leases)\n",
		mode, res.EvictedCount, res.FreedBytes, res.RemainingCount, res.RemainingBytes, res.SkippedLeased)
	for _, it := range res.Manifest {
		fmt.Fprintf(e.out, "  - %s/%s tier=%s runner=%s size=%d reason=%s uri=%s\n",
			it.Namespace, it.Key, it.StorageTier, it.RunnerID, it.SizeBytes, it.Reason, it.StorageURI)
	}
	return nil
}
