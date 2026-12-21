package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"text/tabwriter"
)

const snapshotUsage = "usage: cmo snapshot get PROJECT | set PROJECT [--open-prs N] [--commit SHA] [--version VER] [--health STATUS] [--ttl SECONDS] [--meta JSON] | list | invalidate PROJECT | delete PROJECT [--json]"

func cmdSnapshot(ctx context.Context, args []string, e env) error {
	if len(args) == 0 {
		return errors.New(snapshotUsage)
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprintln(e.out, snapshotUsage)
		return nil
	}
	sub, rest := args[0], args[1:]
	fs := flags("snapshot "+sub, e)
	asJSON := fs.Bool("json", false, "JSON output")
	openPRs := fs.Int("open-prs", 0, "number of open pull requests")
	commit := fs.String("commit", "", "last green commit SHA")
	ver := fs.String("version", "", "live deployed version")
	health := fs.String("health", "unknown", "health status (healthy, degraded, down, unknown)")
	ttl := fs.Int64("ttl", 300, "snapshot TTL in seconds")
	metaStr := fs.String("meta", "", "custom metadata JSON object")
	pos, err := parseInterspersed(fs, rest)
	if err != nil {
		return err
	}
	c, _, err := authed(e)
	if err != nil {
		return err
	}
	need := func(n int) error {
		if len(pos) < n {
			return errors.New(snapshotUsage)
		}
		return nil
	}
	out := func(v any) error { return printJSON(e.out, v) }

	switch sub {
	case "get":
		if err := need(1); err != nil {
			return err
		}
		var r map[string]any
		if err := c.Do(ctx, "GET", "/api/snapshots/"+url.PathEscape(pos[0]), nil, &r); err != nil {
			return err
		}
		if *asJSON {
			return out(r)
		}
		fmt.Fprintf(e.out, "project: %v\nhealth: %v\nversion: %v\nlast_green_commit: %v\nopen_prs: %v\nstale: %v\nfreshness_age_seconds: %v\nttl_seconds: %v\n",
			r["project"], r["health"], r["live_version"], r["last_green_commit"], r["open_prs"], r["stale"], r["freshness_age_seconds"], r["ttl_seconds"])
		return nil

	case "set":
		if err := need(1); err != nil {
			return err
		}
		body := map[string]any{
			"open_prs":          *openPRs,
			"last_green_commit": *commit,
			"live_version":      *ver,
			"health":            *health,
			"ttl_seconds":       *ttl,
		}
		if *metaStr != "" {
			var m map[string]any
			if err := json.Unmarshal([]byte(*metaStr), &m); err != nil {
				return fmt.Errorf("--meta must be a valid JSON object: %w", err)
			}
			body["metadata"] = m
		}
		var r map[string]any
		if err := c.Do(ctx, "PUT", "/api/snapshots/"+url.PathEscape(pos[0]), body, &r); err != nil {
			return err
		}
		if *asJSON {
			return out(r)
		}
		fmt.Fprintf(e.out, "saved snapshot %v (health=%v, ttl=%vs)\n", r["project"], r["health"], r["ttl_seconds"])
		return nil

	case "list", "ls":
		var r struct {
			Snapshots []struct {
				Project             string `json:"project"`
				Health              string `json:"health"`
				LiveVersion         string `json:"live_version"`
				OpenPRs             int    `json:"open_prs"`
				FreshnessAgeSeconds int64  `json:"freshness_age_seconds"`
				TTLSeconds          int64  `json:"ttl_seconds"`
				Stale               bool   `json:"stale"`
			} `json:"snapshots"`
			Count      int `json:"count"`
			StaleCount int `json:"stale_count"`
		}
		if err := c.Do(ctx, "GET", "/api/snapshots", nil, &r); err != nil {
			return err
		}
		if *asJSON {
			return out(r)
		}
		tw := tabwriter.NewWriter(e.out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "PROJECT\tHEALTH\tVERSION\tOPEN_PRS\tAGE\tTTL\tSTATE")
		for _, s := range r.Snapshots {
			state := "fresh"
			if s.Stale {
				state = "stale"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%ds\t%ds\t%s\n", s.Project, s.Health, s.LiveVersion, s.OpenPRs, s.FreshnessAgeSeconds, s.TTLSeconds, state)
		}
		return tw.Flush()

	case "invalidate":
		if err := need(1); err != nil {
			return err
		}
		var r map[string]any
		if err := c.Do(ctx, "POST", "/api/snapshots/"+url.PathEscape(pos[0])+"/invalidate", nil, &r); err != nil {
			return err
		}
		if *asJSON {
			return out(r)
		}
		fmt.Fprintf(e.out, "invalidated snapshot %v (stale=%v)\n", r["project"], r["stale"])
		return nil

	case "delete", "rm":
		if err := need(1); err != nil {
			return err
		}
		if err := c.Do(ctx, "DELETE", "/api/snapshots/"+url.PathEscape(pos[0]), nil, nil); err != nil {
			return err
		}
		if *asJSON {
			return out(map[string]any{"deleted": pos[0]})
		}
		fmt.Fprintf(e.out, "deleted snapshot %s\n", pos[0])
		return nil
	}
	return errors.New(snapshotUsage)
}
