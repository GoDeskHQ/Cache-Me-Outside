package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmo/client"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/compat"
)

// cmdCompat runs the read-only protocol parity check against any
// Redis-compatible endpoint.
func cmdCompat(ctx context.Context, args []string, e env) error {
	if len(args) == 0 || args[0] != "check" {
		return errors.New("usage: cmo compat check --addr HOST:PORT [--tls] [--user USER] [--password-stdin] [--json]")
	}
	fs := flags("compat check", e)
	addr := fs.String("addr", "", "HOST:PORT of the server")
	useTLS := fs.Bool("tls", false, "connect with TLS")
	serverName := fs.String("server-name", "", "TLS server name (defaults to the host)")
	user := fs.String("user", "", "ACL username")
	pwStdin := fs.Bool("password-stdin", false, "read the password from stdin (otherwise "+compat.PasswordEnv+")")
	timeout := fs.Duration("timeout", 5*time.Second, "connection timeout")
	asJSON := fs.Bool("json", false, "JSON output")
	if _, err := parseInterspersed(fs, args[1:]); err != nil {
		return err
	}
	if *addr == "" {
		return errors.New("--addr is required")
	}
	pw := e.getenv(compat.PasswordEnv)
	if *pwStdin {
		l, err := readLine(e.in)
		if err != nil {
			return err
		}
		pw = l
	}
	rep, err := compat.Probe(ctx, compat.ProbeOptions{Addr: *addr, Username: *user, Password: pw, TLS: *useTLS, ServerName: *serverName, Timeout: *timeout})
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(e.out, rep)
	}
	fmt.Fprintf(e.out, "server:   %s %s (RESP%d, tls %s, cluster %s)\n", firstNonEmpty(rep.Engine, "unknown"), rep.Version, rep.Protocol, onoff(rep.TLS), onoff(rep.Cluster))
	fmt.Fprintf(e.out, "commands: %d   modules: %s\n\n", rep.Commands, firstNonEmpty(strings.Join(rep.Modules, ", "), "none"))
	tw := tabwriter.NewWriter(e.out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "CHECK\tRESULT\tDETAIL")
	failed := 0
	for _, c := range rep.Checks {
		res := "ok"
		if !c.OK {
			res, failed = "FAIL", failed+1
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", c.Name, res, c.Detail)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d checks failed", failed, len(rep.Checks))
	}
	return nil
}

type connectInfo struct {
	Endpoint         compat.Endpoint  `json:"endpoint"`
	ConnectionString string           `json:"connection_string"`
	PasswordEnv      string           `json:"password_env"`
	Snippets         []compat.Snippet `json:"snippets"`
}

func connectCmd(ctx context.Context, c *client.Client, base, clientName, user string, asJSON bool, e env) error {
	q := url.Values{}
	if clientName != "" {
		q.Set("client", clientName)
	}
	if user != "" {
		q.Set("user", user)
	}
	path := base + "/connect"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var ci connectInfo
	if err := c.Do(ctx, "GET", path, nil, &ci); err != nil {
		return err
	}
	if asJSON {
		return printJSON(e.out, ci)
	}
	fmt.Fprintf(e.out, "connection: %s\n", ci.ConnectionString)
	fmt.Fprintf(e.out, "password:   set %s (never stored in snippets)\n", ci.PasswordEnv)
	for _, s := range ci.Snippets {
		fmt.Fprintf(e.out, "\n# %s (%s)\n", s.Title, s.Language)
		if s.Install != "" {
			fmt.Fprintf(e.out, "# install: %s\n", s.Install)
		}
		fmt.Fprintln(e.out, strings.TrimRight(s.Code, "\n"))
	}
	return nil
}

type snapshot struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	Node        string `json:"node"`
	Detail      string `json:"detail"`
	RequestedAt int64  `json:"requested_at"`
	UpdatedAt   int64  `json:"updated_at"`
}

func snapshotCmd(ctx context.Context, c *client.Client, base string, list, asJSON bool, e env) error {
	if !list {
		var s snapshot
		if err := c.Do(ctx, "POST", base+"/snapshots", nil, &s); err != nil {
			return err
		}
		if asJSON {
			return printJSON(e.out, s)
		}
		fmt.Fprintf(e.out, "snapshot %s %s; the node agent runs it on its next cycle\n", s.ID, s.Status)
		return nil
	}
	var out struct {
		Snapshots []snapshot `json:"snapshots"`
	}
	if err := c.Do(ctx, "GET", base+"/snapshots", nil, &out); err != nil {
		return err
	}
	if asJSON {
		return printJSON(e.out, out.Snapshots)
	}
	tw := tabwriter.NewWriter(e.out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATUS\tREQUESTED\tDETAIL")
	for _, s := range out.Snapshots {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", s.ID, s.Status, time.Unix(s.RequestedAt, 0).UTC().Format(time.RFC3339), s.Detail)
	}
	return tw.Flush()
}
