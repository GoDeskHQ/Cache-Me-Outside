package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"text/tabwriter"
	"time"
)

const memoryUsage = "usage: cmo memory banks | create-bank NAME | remember BANK KIND CONTENT [--key K] [--tag T] [--session S] [--ttl SECONDS] | recall BANK [QUERY] [--kind K] [--as-of UNIX] | brief BANK [--session S] | forget BANK ID | export BANK | import BANK < file.json | checkpoint BANK NAME | restore BANK CHECKPOINT_ID"

func cmdMemory(ctx context.Context, args []string, e env) error {
	if len(args) == 0 {
		return errors.New(memoryUsage)
	}
	sub, rest := args[0], args[1:]
	fs := flags("memory "+sub, e)
	asJSON := fs.Bool("json", false, "JSON output")
	key := fs.String("key", "", "memory key (a new memory with the same key supersedes the old one)")
	session := fs.String("session", "", "session id")
	kind := fs.String("kind", "", "memory kind filter")
	asOf := fs.Int64("as-of", 0, "recall as of this unix time")
	ttl := fs.Int64("ttl", 0, "expire after this many seconds")
	limit := fs.Int("limit", 20, "maximum results")
	retention := fs.Int("retention-days", 0, "keep superseded memories this many days (0 keeps them)")
	allBanks := fs.Bool("all", false, "include all memory banks (autosave)")
	outPath := fs.String("out", "", "output file path (autosave)")
	cpPrefix := fs.String("checkpoint-prefix", "autosave", "checkpoint name prefix (autosave)")
	encryptKeyEnv := fs.String("encrypt-key-env", "CMO_AUTOSAVE_KEY", "env var with encryption passphrase for autosave bundle")
	bankFlag := fs.String("bank", "", "limit rotate-key to one bank")
	var tags multiFlag
	fs.Var(&tags, "tag", "tag (repeatable)")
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
			return errors.New(memoryUsage)
		}
		return nil
	}
	bank := func() string { return "/api/memory/banks/" + url.PathEscape(pos[0]) }
	out := func(v any) error { return printJSON(e.out, v) }
	switch sub {
	case "banks":
		var r struct {
			Banks []struct {
				Name          string `json:"name"`
				RetentionDays int    `json:"retention_days"`
				CreatedAt     int64  `json:"created_at"`
			} `json:"banks"`
			Encrypted bool `json:"encrypted"`
		}
		if err := c.Do(ctx, "GET", "/api/memory/banks", nil, &r); err != nil {
			return err
		}
		if *asJSON {
			return out(r)
		}
		tw := tabwriter.NewWriter(e.out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "BANK\tRETENTION\tCREATED")
		for _, b := range r.Banks {
			fmt.Fprintf(tw, "%s\t%dd\t%s\n", b.Name, b.RetentionDays, time.Unix(b.CreatedAt, 0).UTC().Format("2006-01-02"))
		}
		fmt.Fprintf(tw, "\nencrypted at rest: %s\n", onoff(r.Encrypted))
		return tw.Flush()
	case "create-bank":
		if err := need(1); err != nil {
			return err
		}
		var r map[string]any
		if err := c.Do(ctx, "POST", "/api/memory/banks", map[string]any{"name": pos[0], "retention_days": *retention}, &r); err != nil {
			return err
		}
		fmt.Fprintf(e.out, "created bank %s\n", pos[0])
		return nil
	case "remember":
		if err := need(3); err != nil {
			return err
		}
		body := map[string]any{"kind": pos[1], "content": strings.Join(pos[2:], " "), "key": *key, "session": *session, "ttl_seconds": *ttl}
		if len(tags) > 0 {
			body["tags"] = []string(tags)
		}
		var r struct {
			Memory struct {
				ID string `json:"id"`
			} `json:"memory"`
			Superseded string `json:"superseded"`
			Duplicate  bool   `json:"duplicate"`
		}
		if err := c.Do(ctx, "POST", bank()+"/memories", body, &r); err != nil {
			return err
		}
		if *asJSON {
			return out(r)
		}
		switch {
		case r.Duplicate:
			fmt.Fprintf(e.out, "already remembered as %s\n", r.Memory.ID)
		case r.Superseded != "":
			fmt.Fprintf(e.out, "remembered %s (supersedes %s)\n", r.Memory.ID, r.Superseded)
		default:
			fmt.Fprintf(e.out, "remembered %s\n", r.Memory.ID)
		}
		return nil
	case "recall":
		if err := need(1); err != nil {
			return err
		}
		q := url.Values{"limit": {fmt.Sprint(*limit)}}
		if len(pos) > 1 {
			q.Set("q", strings.Join(pos[1:], " "))
		}
		if *kind != "" {
			q.Set("kind", *kind)
		}
		if *session != "" {
			q.Set("session", *session)
		}
		if *asOf > 0 {
			q.Set("as_of", fmt.Sprint(*asOf))
		}
		var r struct {
			Memories []struct {
				ID      string `json:"id"`
				Kind    string `json:"kind"`
				Key     string `json:"key"`
				Content string `json:"content"`
			} `json:"memories"`
		}
		if err := c.Do(ctx, "GET", bank()+"/memories?"+q.Encode(), nil, &r); err != nil {
			return err
		}
		if *asJSON {
			return out(r.Memories)
		}
		for _, m := range r.Memories {
			k := ""
			if m.Key != "" {
				k = " [" + m.Key + "]"
			}
			fmt.Fprintf(e.out, "%s %s%s: %s\n", m.ID, m.Kind, k, m.Content)
		}
		if len(r.Memories) == 0 {
			fmt.Fprintln(e.out, "no memories match")
		}
		return nil
	case "brief":
		if err := need(1); err != nil {
			return err
		}
		p := bank() + "/brief"
		if *session != "" {
			p += "?session=" + url.QueryEscape(*session)
		}
		var r map[string]any
		if err := c.Do(ctx, "GET", p, nil, &r); err != nil {
			return err
		}
		if *asJSON {
			return out(r)
		}
		if st, ok := r["status"].(map[string]any); ok {
			fmt.Fprintf(e.out, "status: %v\n", st["content"])
		}
		for _, sec := range []string{"preferences", "decisions", "events", "context"} {
			items, _ := r[sec].([]any)
			if len(items) == 0 {
				continue
			}
			fmt.Fprintf(e.out, "\n%s:\n", sec)
			for _, it := range items {
				fmt.Fprintf(e.out, "  - %v\n", it.(map[string]any)["content"])
			}
		}
		return nil
	case "forget":
		if err := need(2); err != nil {
			return err
		}
		if err := c.Do(ctx, "DELETE", bank()+"/memories/"+url.PathEscape(pos[1]), nil, nil); err != nil {
			return err
		}
		fmt.Fprintf(e.out, "forgot %s\n", pos[1])
		return nil
	case "export":
		if err := need(1); err != nil {
			return err
		}
		var r json.RawMessage
		if err := c.Do(ctx, "GET", bank()+"/export", nil, &r); err != nil {
			return err
		}
		_, err := e.out.Write(append(r, '\n'))
		return err
	case "import":
		if err := need(1); err != nil {
			return err
		}
		b, err := io.ReadAll(io.LimitReader(e.in, 1<<20))
		if err != nil {
			return err
		}
		var body any
		if err := json.Unmarshal(b, &body); err != nil {
			return fmt.Errorf("stdin is not JSON: %v", err)
		}
		var r map[string]any
		if err := c.Do(ctx, "POST", bank()+"/import", body, &r); err != nil {
			return err
		}
		fmt.Fprintf(e.out, "imported %v new, %v already present\n", r["added"], r["duplicates"])
		return nil
	case "checkpoint":
		if err := need(2); err != nil {
			return err
		}
		var r map[string]any
		if err := c.Do(ctx, "POST", bank()+"/checkpoints", map[string]any{"name": pos[1]}, &r); err != nil {
			return err
		}
		fmt.Fprintf(e.out, "checkpoint %v saved (%v memories)\n", r["id"], r["count"])
		return nil
	case "restore":
		if err := need(2); err != nil {
			return err
		}
		var r map[string]any
		if err := c.Do(ctx, "POST", bank()+"/checkpoints/"+url.PathEscape(pos[1])+"/restore", nil, &r); err != nil {
			return err
		}
		fmt.Fprintf(e.out, "restored %v, retired %v\n", r["restored"], r["retired"])
		return nil
	case "autosave":
		return runMemoryAutosave(ctx, c, e, pos, *allBanks, *outPath, *cpPrefix, *encryptKeyEnv, *asJSON)
	case "rotate-key":
		bName := *bankFlag
		if bName == "" && len(pos) > 0 {
			bName = pos[0]
		}
		return runMemoryRotateKey(ctx, c, e, bName, *asJSON)
	}
	return errors.New(memoryUsage)
}
