package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// cmo tokens / cmo admin-tokens / cmo apps: CLI parity for dashboard API
// tokens, admin dashboard tokens and connected apps. All support --json.

func splitList(s string) []string {
	out := []string{}
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func cmdTokens(ctx context.Context, args []string, e env) error {
	if len(args) == 0 {
		return errors.New("usage: cmo tokens list|create|revoke [--json]")
	}
	c, _, err := authed(e)
	if err != nil {
		return err
	}
	switch args[0] {
	case "list", "ls":
		fs := flags("tokens list", e)
		asJSON := fs.Bool("json", false, "JSON output")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		var res struct {
			Tokens []map[string]any `json:"tokens"`
		}
		if err := c.Do(ctx, "GET", "/api/v1/account/tokens/scoped?limit=100", nil, &res); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(e.out, res)
		}
		for _, t := range res.Tokens {
			fmt.Fprintf(e.out, "%v\t%v\t%v\t%v\n", t["id"], t["name"], t["prefix"], t["scopes"])
		}
		return nil
	case "create":
		fs := flags("tokens create", e)
		name := fs.String("name", "", "token label")
		scopes := fs.String("scopes", "", "comma-separated scopes (empty = full account access)")
		ttl := fs.Int("ttl-days", 90, "days until expiry (1-365)")
		asJSON := fs.Bool("json", false, "JSON output")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *name == "" {
			return errors.New("--name is required")
		}
		var res map[string]any
		if err := c.Do(ctx, "POST", "/api/v1/account/tokens/scoped", map[string]any{"name": *name, "scopes": splitList(*scopes), "ttl_days": *ttl}, &res); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(e.out, res)
		}
		fmt.Fprintf(e.out, "Token (shown once): %v\n", res["token"])
		return nil
	case "revoke", "rm":
		fs := flags("tokens revoke", e)
		asJSON := fs.Bool("json", false, "JSON output")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: cmo tokens revoke TOKEN_ID")
		}
		if err := c.Do(ctx, "DELETE", "/api/v1/account/tokens/scoped/"+url.PathEscape(fs.Arg(0)), nil, nil); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(e.out, map[string]any{"revoked": fs.Arg(0)})
		}
		fmt.Fprintln(e.out, "Revoked", fs.Arg(0))
		return nil
	}
	return fmt.Errorf("unknown tokens command %q", args[0])
}

func cmdAdminTokens(ctx context.Context, args []string, e env) error {
	if len(args) == 0 {
		return errors.New("usage: cmo admin-tokens list|create|revoke [--json]")
	}
	c, _, err := authed(e)
	if err != nil {
		return err
	}
	switch args[0] {
	case "list", "ls":
		fs := flags("admin-tokens list", e)
		asJSON := fs.Bool("json", false, "JSON output")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		var res struct {
			Tokens []map[string]any `json:"tokens"`
		}
		if err := c.Do(ctx, "GET", "/api/v1/admin/tokens?limit=100", nil, &res); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(e.out, res)
		}
		for _, t := range res.Tokens {
			fmt.Fprintf(e.out, "%v\t%v\t%v\t%v\t%v\n", t["id"], t["name"], t["kind"], t["prefix"], t["scopes"])
		}
		return nil
	case "create":
		fs := flags("admin-tokens create", e)
		name := fs.String("name", "", "token label")
		kind := fs.String("kind", "fine", "global or fine")
		scopes := fs.String("scopes", "", "comma-separated admin scopes (fine-grained)")
		ttl := fs.Int("ttl-days", 90, "days until expiry (1-365)")
		asJSON := fs.Bool("json", false, "JSON output")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *name == "" {
			return errors.New("--name is required")
		}
		var res map[string]any
		if err := c.Do(ctx, "POST", "/api/v1/admin/tokens", map[string]any{"name": *name, "kind": *kind, "scopes": splitList(*scopes), "ttl_days": *ttl}, &res); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(e.out, res)
		}
		fmt.Fprintf(e.out, "Admin token (shown once): %v\n", res["token"])
		return nil
	case "revoke", "rm":
		fs := flags("admin-tokens revoke", e)
		asJSON := fs.Bool("json", false, "JSON output")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: cmo admin-tokens revoke TOKEN_ID")
		}
		if err := c.Do(ctx, "DELETE", "/api/v1/admin/tokens/"+url.PathEscape(fs.Arg(0)), nil, nil); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(e.out, map[string]any{"revoked": fs.Arg(0)})
		}
		fmt.Fprintln(e.out, "Revoked", fs.Arg(0))
		return nil
	}
	return fmt.Errorf("unknown admin-tokens command %q", args[0])
}

func cmdApps(ctx context.Context, args []string, e env) error {
	fs := flags("apps", e)
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, _, err := authed(e)
	if err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) == 0 || rest[0] == "list" {
		var res map[string]any
		if err := c.Do(ctx, "GET", "/api/v1/account/connected-apps", nil, &res); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(e.out, res)
		}
		for _, a := range res["connected_apps"].([]any) {
			m := a.(map[string]any)
			fmt.Fprintf(e.out, "%v\t%v\t%v\n", m["id"], m["client_name"], m["scopes"])
		}
		return nil
	}
	if rest[0] == "revoke" && len(rest) == 2 {
		if err := c.Do(ctx, "DELETE", "/api/v1/account/connected-apps/"+url.PathEscape(rest[1]), nil, nil); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(e.out, map[string]any{"revoked": rest[1]})
		}
		fmt.Fprintln(e.out, "Revoked", rest[1])
		return nil
	}
	return errors.New("usage: cmo apps [list|revoke GRANT_ID] [--json]")
}
