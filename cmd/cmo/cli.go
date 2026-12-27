package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmo/client"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmo/creds"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmo/host"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmo/selfupdate"
	"golang.org/x/term"
)

type env struct {
	in     io.Reader
	out    io.Writer
	err    io.Writer
	getenv func(string) string
	// readSecret reads a password without echo (replaced in tests).
	readSecret func(prompt string) (string, error)
	runner     host.Runner
}

const usage = `cmo: Cache Me Outside CLI

Control plane:
  cmo login [--server URL] [--email EMAIL] [--password-stdin]
  cmo logout | cmo whoami
  cmo instances list|create|inspect|start|stop|delete|config|metrics [args]
  cmo instances acl list|add|remove INSTANCE [USERNAME]
  cmo instances keys list|add|revoke INSTANCE [KEY]
  cmo instances connect INSTANCE [--client NAME] [--user USER]
  cmo instances snapshot|snapshots INSTANCE

Agent memory:
  cmo memory banks | create-bank NAME
  cmo memory remember BANK KIND CONTENT [--key K] [--tag T] [--session S]
  cmo memory recall BANK [QUERY] [--kind K] [--as-of UNIX] | brief BANK
  cmo memory forget|export|import|checkpoint|restore|autosave|rotate-key BANK [ARG]
  cmo snapshot get|set|list|invalidate|delete PROJECT [flags]
  cmo sidekar connect|bridge [flags]

RailYard build-cache index:
  cmo build-cache put NAMESPACE KEY --digest SHA256 --size BYTES [--runner R] [--machine M] [--tier disk] [--uri URI] [--tag T] [--ttl SEC]
  cmo build-cache get NAMESPACE KEY [--runner R] [--machine M] | list [--namespace NS] [--prefix P] [--tier T]
  cmo build-cache lease NAMESPACE KEY --runner R [--machine M] [--ttl SEC] | release LEASE_ID
  cmo build-cache evict [--namespace NS] [--tier T] [--max-bytes N] [--older-than SEC] [--dry-run]

Live import from Redis or Valkey:
  cmo migrate --from redis://SOURCE --to rediss://TARGET [--dry-run] [--pattern P]

Client compatibility:
  cmo compat check --addr HOST:PORT [--tls] [--user USER] [--password-stdin]

Persistence disk safety (headless):
  cmo disk status --addr HOST:PORT [--tls] [--user USER] [--password-stdin]
  cmo disk config --addr HOST:PORT [--min-free B] [--max-pct N] [--action skip-save|stop-writes] [--persist-max B] [--rdb-max B] [--aof-max B]
  cmo disk prune --dir PATH [--dry-run]

Server hosting (Linux):
  cmo host init|up|down|status|logs|backup|restore|upgrade|auto-update|uninstall

API tokens and connected apps:
  cmo tokens list|create|revoke [--json]
  cmo admin-tokens list|create|revoke [--json]   (admin dashboard: global and fine-grained)
  cmo apps [list|revoke GRANT_ID] [--json]

Updates:
  cmo self-update [--check]     (applies only with SELF_UPDATE_ENABLED=true)
  cmo version

Add --json to most commands for machine-readable output.
`

func run(args []string, e env) int {
	if e.readSecret == nil {
		e.readSecret = func(prompt string) (string, error) {
			fmt.Fprint(e.err, prompt)
			if f, ok := e.in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
				b, err := term.ReadPassword(int(f.Fd()))
				fmt.Fprintln(e.err)
				return string(b), err
			}
			return readLine(e.in)
		}
	}
	if e.runner == nil {
		e.runner = host.ExecRunner
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(e.out, usage)
		return 0
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var err error
	switch args[0] {
	case "version":
		fmt.Fprintln(e.out, version)
	case "login":
		err = cmdLogin(ctx, args[1:], e)
	case "logout":
		err = cmdLogout(ctx, e)
	case "whoami":
		err = cmdWhoami(ctx, args[1:], e)
	case "instances", "instance", "i":
		err = cmdInstances(ctx, args[1:], e)
	case "compat":
		err = cmdCompat(ctx, args[1:], e)
	case "disk", "persistence":
		err = cmdDisk(ctx, args[1:], e)
	case "migrate":
		err = cmdMigrate(ctx, args[1:], e)
	case "memory", "mem":
		err = cmdMemory(ctx, args[1:], e)
	case "build-cache", "bc":
		err = cmdBuildCache(ctx, args[1:], e)
	case "snapshot", "snapshots", "snap":
		err = cmdSnapshot(ctx, args[1:], e)
	case "sidekar":
		err = cmdSidekar(ctx, args[1:], e)
	case "host":
		err = cmdHost(ctx, args[1:], e)
	case "tokens":
		err = cmdTokens(ctx, args[1:], e)
	case "admin-tokens":
		err = cmdAdminTokens(ctx, args[1:], e)
	case "apps", "connected-apps":
		err = cmdApps(ctx, args[1:], e)
	case "self-update":
		err = cmdSelfUpdate(ctx, args[1:], e)
	default:
		err = fmt.Errorf("unknown command %q (run 'cmo help')", args[0])
	}
	if err != nil {
		fmt.Fprintln(e.err, "error:", err)
		return 1
	}
	return 0
}

func readLine(r io.Reader) (string, error) {
	s, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && s == "" {
		return "", err
	}
	return strings.TrimRight(s, "\r\n"), nil
}

func flags(name string, e env) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(e.err)
	return fs
}

// parseInterspersed lets flags follow positional arguments.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

func authed(e env) (*client.Client, *creds.Credentials, error) {
	if e.getenv != nil {
		srv := strings.TrimSpace(e.getenv("CMO_SERVER"))
		tok := strings.TrimSpace(e.getenv("CMO_TOKEN"))
		if tok == "" {
			tok = strings.TrimSpace(e.getenv("CMO_API_TOKEN"))
		}
		if srv != "" && tok != "" {
			checked, err := client.CheckServer(srv)
			if err != nil {
				return nil, nil, err
			}
			cr := &creds.Credentials{Server: checked, Token: tok}
			return &client.Client{Server: checked, Token: tok}, cr, nil
		}
	}
	c, err := creds.Load()
	if err != nil {
		return nil, nil, err
	}
	return &client.Client{Server: c.Server, Token: c.Token}, c, nil
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func cmdLogin(ctx context.Context, args []string, e env) error {
	fs := flags("login", e)
	server := fs.String("server", e.getenv("CMO_SERVER"), "cmod URL (https)")
	email := fs.String("email", "", "account email")
	pwStdin := fs.Bool("password-stdin", false, "read the password from stdin")
	name := fs.String("token-name", "cmo-cli", "name for the API token")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *server == "" {
		return errors.New("--server (or CMO_SERVER) is required")
	}
	srv, err := client.CheckServer(*server)
	if err != nil {
		return err
	}
	in := bufio.NewReader(e.in)
	if *email == "" {
		fmt.Fprint(e.err, "Email: ")
		s, _ := in.ReadString('\n')
		*email = strings.TrimSpace(s)
	}
	var pw string
	if *pwStdin {
		s, _ := in.ReadString('\n')
		pw = strings.TrimRight(s, "\r\n")
	} else if pw, err = e.readSecret("Password: "); err != nil {
		return err
	}
	c := &client.Client{Server: srv}
	var res struct {
		Token             string `json:"token"`
		TwoFactorRequired bool   `json:"two_factor_required"`
		ChallengeID       string `json:"challenge_id"`
		TokenInfo         struct {
			ID string `json:"id"`
		} `json:"token_info"`
		User struct {
			Email string `json:"email"`
		} `json:"user"`
	}
	if err := c.Do(ctx, "POST", "/api/auth/login", map[string]any{"email": *email, "password": pw, "issue_token": true, "token_name": *name}, &res); err != nil {
		return err
	}
	if res.TwoFactorRequired {
		code, err := e.readSecret("Sign-in code from your email: ")
		if err != nil {
			return err
		}
		if err := c.Do(ctx, "POST", "/api/auth/login/2fa", map[string]any{"email": *email, "challenge_id": res.ChallengeID, "code": strings.TrimSpace(code), "issue_token": true, "token_name": *name}, &res); err != nil {
			return err
		}
	}
	if res.Token == "" {
		return errors.New("server did not issue a token")
	}
	if err := creds.Save(creds.Credentials{Server: srv, Email: res.User.Email, Token: res.Token, TokenID: res.TokenInfo.ID}); err != nil {
		return err
	}
	p, _ := creds.Path()
	fmt.Fprintf(e.out, "Logged in to %s as %s (token saved to %s)\n", srv, res.User.Email, p)
	return nil
}

func cmdLogout(ctx context.Context, e env) error {
	if c, cr, err := authed(e); err == nil && cr.TokenID != "" {
		// Revoke this token server-side; a failure still removes the local copy.
		if err := c.Do(ctx, "DELETE", "/api/account/tokens/"+url.PathEscape(cr.TokenID), nil, nil); err != nil {
			fmt.Fprintln(e.err, "warning: could not revoke the token on the server:", err)
		}
	}
	if err := creds.Remove(); err != nil {
		return err
	}
	fmt.Fprintln(e.out, "Logged out.")
	return nil
}

func cmdWhoami(ctx context.Context, args []string, e env) error {
	fs := flags("whoami", e)
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, cr, err := authed(e)
	if err != nil {
		return err
	}
	var me struct {
		User struct {
			Email         string `json:"email"`
			Role          string `json:"role"`
			EmailVerified bool   `json:"email_verified"`
			TwoFA         bool   `json:"two_factor_enabled"`
		} `json:"user"`
		IsAdmin bool `json:"is_admin"`
	}
	if err := c.Do(ctx, "GET", "/api/account", nil, &me); err != nil {
		return err
	}
	if *asJSON {
		return printJSON(e.out, map[string]any{"server": cr.Server, "email": me.User.Email, "role": me.User.Role, "admin": me.IsAdmin, "two_factor": me.User.TwoFA})
	}
	fmt.Fprintf(e.out, "%s on %s (role %s, 2FA %s)\n", me.User.Email, cr.Server, me.User.Role, onoff(me.User.TwoFA))
	return nil
}

func onoff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

type instance struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Status         string            `json:"status"`
	MemoryMB       int               `json:"memory_mb"`
	EvictionPolicy string            `json:"eviction_policy"`
	Encrypted      bool              `json:"encrypted"`
	Settings       map[string]string `json:"settings"`
	CreatedAt      int64             `json:"created_at"`
}

// resolve accepts an instance id or name.
func resolve(ctx context.Context, c *client.Client, ref string) (*instance, error) {
	var list struct {
		Instances []instance `json:"instances"`
	}
	if err := c.Do(ctx, "GET", "/api/instances", nil, &list); err != nil {
		return nil, err
	}
	for i := range list.Instances {
		if list.Instances[i].ID == ref || list.Instances[i].Name == ref {
			return &list.Instances[i], nil
		}
	}
	return nil, fmt.Errorf("no instance %q", ref)
}

func cmdInstances(ctx context.Context, args []string, e env) error {
	if len(args) == 0 {
		return errors.New("usage: cmo instances list|create|inspect|start|stop|delete|config|metrics|acl|keys|connect|snapshot|snapshots")
	}
	sub, rest := args[0], args[1:]
	fs := flags("instances "+sub, e)
	asJSON := fs.Bool("json", false, "JSON output")
	mem := fs.Int("memory", 0, "memory in MB")
	policy := fs.String("eviction", "", "eviction policy")
	encrypted := fs.Bool("encrypted", false, "encrypt at rest (create)")
	yes := fs.Bool("yes", false, "confirm deletion without the prompt")
	scope := fs.String("scope", "ro", "key scope ro|rw")
	prefix := fs.String("prefix", "", "key prefix")
	ttl := fs.Int("ttl-days", 90, "key lifetime in days")
	rules := fs.String("rules", "", "ACL rules")
	clientName := fs.String("client", "", "client for connect snippets (redis-cli, valkey-cli, ioredis, redis-py, go-redis, lettuce, jedis)")
	aclUser := fs.String("user", "", "ACL username for connect snippets")
	var sets multiFlag
	fs.Var(&sets, "set", "setting key=value (config; repeatable)")
	pos, err := parseInterspersed(fs, rest)
	if err != nil {
		return err
	}
	c, _, err := authed(e)
	if err != nil {
		return err
	}
	need := func(n int, what string) error {
		if len(pos) < n {
			return fmt.Errorf("usage: cmo instances %s %s", sub, what)
		}
		return nil
	}
	switch sub {
	case "list", "ls":
		var list struct {
			Instances []instance `json:"instances"`
		}
		if err := c.Do(ctx, "GET", "/api/instances", nil, &list); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(e.out, list.Instances)
		}
		tw := tabwriter.NewWriter(e.out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tSTATUS\tMEMORY\tEVICTION\tENCRYPTED\tID")
		for _, i := range list.Instances {
			fmt.Fprintf(tw, "%s\t%s\t%dMB\t%s\t%v\t%s\n", i.Name, i.Status, i.MemoryMB, i.EvictionPolicy, i.Encrypted, i.ID)
		}
		return tw.Flush()
	case "create":
		if err := need(1, "NAME [--memory MB] [--eviction POLICY] [--encrypted]"); err != nil {
			return err
		}
		body := map[string]any{"name": pos[0], "encrypted": *encrypted}
		if *mem > 0 {
			body["memory_mb"] = *mem
		}
		if *policy != "" {
			body["eviction_policy"] = *policy
		}
		var i instance
		if err := c.Do(ctx, "POST", "/api/instances", body, &i); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(e.out, i)
		}
		fmt.Fprintf(e.out, "created %s (%s) %s, %dMB, %s\n", i.Name, i.ID, i.Status, i.MemoryMB, i.EvictionPolicy)
		return nil
	}
	if err := need(1, "INSTANCE"); err != nil {
		return err
	}
	inst, err := resolve(ctx, c, pos[0])
	if err != nil {
		return err
	}
	base := "/api/instances/" + inst.ID
	switch sub {
	case "inspect", "show":
		if *asJSON {
			return printJSON(e.out, inst)
		}
		fmt.Fprintf(e.out, "name:       %s\nid:         %s\nstatus:     %s\nmemory:     %dMB\neviction:   %s\nencrypted:  %v\n", inst.Name, inst.ID, inst.Status, inst.MemoryMB, inst.EvictionPolicy, inst.Encrypted)
		for k, v := range inst.Settings {
			fmt.Fprintf(e.out, "setting:    %s=%s\n", k, v)
		}
		return nil
	case "start", "stop":
		var i instance
		if err := c.Do(ctx, "POST", base+"/"+sub, nil, &i); err != nil {
			return err
		}
		fmt.Fprintf(e.out, "%s is %s\n", i.Name, i.Status)
		return nil
	case "delete", "rm":
		if !*yes {
			fmt.Fprintf(e.err, "This permanently deletes %s, its users, keys and encryption key.\nType the instance name to confirm: ", inst.Name)
			got, _ := readLine(e.in)
			if strings.TrimSpace(got) != inst.Name {
				return errors.New("not confirmed; nothing was deleted")
			}
		}
		if err := c.Do(ctx, "DELETE", base+"?confirm="+url.QueryEscape(inst.Name), nil, nil); err != nil {
			return err
		}
		fmt.Fprintf(e.out, "deleted %s\n", inst.Name)
		return nil
	case "config":
		body := map[string]any{}
		if *mem > 0 {
			body["memory_mb"] = *mem
		}
		if *policy != "" {
			body["eviction_policy"] = *policy
		}
		if len(sets) > 0 {
			m := map[string]string{}
			for _, kv := range sets {
				k, v, ok := strings.Cut(kv, "=")
				if !ok {
					return fmt.Errorf("--set wants key=value, got %q", kv)
				}
				m[k] = v
			}
			body["settings"] = m
		}
		if len(body) == 0 {
			return printJSON(e.out, map[string]any{"memory_mb": inst.MemoryMB, "eviction_policy": inst.EvictionPolicy, "settings": inst.Settings})
		}
		var i instance
		if err := c.Do(ctx, "PATCH", base+"/config", body, &i); err != nil {
			return err
		}
		fmt.Fprintf(e.out, "updated %s: %dMB, %s\n", i.Name, i.MemoryMB, i.EvictionPolicy)
		return nil
	case "metrics":
		var m map[string]any
		if err := c.Do(ctx, "GET", base+"/metrics", nil, &m); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(e.out, m)
		}
		for _, k := range []string{"source", "used_memory_bytes", "max_memory_bytes", "keys", "ops_per_sec", "hit_ratio", "connected_clients"} {
			fmt.Fprintf(e.out, "%-18s %v\n", k+":", m[k])
		}
		return nil
	case "connect":
		return connectCmd(ctx, c, base, *clientName, *aclUser, *asJSON, e)
	case "snapshot", "snapshots":
		return snapshotCmd(ctx, c, base, sub == "snapshots", *asJSON, e)
	case "acl":
		return aclCmd(ctx, c, base, pos[1:], *rules, *asJSON, e)
	case "keys":
		return keysCmd(ctx, c, base, pos[1:], *scope, *prefix, *ttl, *asJSON, e)
	}
	return fmt.Errorf("unknown instances command %q", sub)
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

// For acl/keys the instance comes first: cmo instances acl INSTANCE list|add|remove [USER].
func aclCmd(ctx context.Context, c *client.Client, base string, args []string, rules string, asJSON bool, e env) error {
	op := "list"
	if len(args) > 0 {
		op = args[0]
	}
	switch op {
	case "list":
		var r struct {
			Users []struct {
				Username string `json:"username"`
				Rules    string `json:"rules"`
			} `json:"acl_users"`
		}
		if err := c.Do(ctx, "GET", base+"/acl-users", nil, &r); err != nil {
			return err
		}
		if asJSON {
			return printJSON(e.out, r.Users)
		}
		for _, u := range r.Users {
			fmt.Fprintf(e.out, "%s\t%s\n", u.Username, u.Rules)
		}
		return nil
	case "add":
		if len(args) < 2 {
			return errors.New("usage: cmo instances acl INSTANCE add USERNAME [--rules RULES]")
		}
		body := map[string]any{"username": args[1]}
		if rules != "" {
			body["rules"] = rules
		}
		var r struct {
			Password string `json:"password"`
		}
		if err := c.Do(ctx, "POST", base+"/acl-users", body, &r); err != nil {
			return err
		}
		// The ACL password is the deliverable here, shown once like the console does.
		fmt.Fprintf(e.out, "added %s\npassword (shown once): %s\n", args[1], r.Password)
		return nil
	case "remove", "rm":
		if len(args) < 2 {
			return errors.New("usage: cmo instances acl INSTANCE remove USERNAME")
		}
		if err := c.Do(ctx, "DELETE", base+"/acl-users/"+url.PathEscape(args[1]), nil, nil); err != nil {
			return err
		}
		fmt.Fprintf(e.out, "removed %s\n", args[1])
		return nil
	}
	return fmt.Errorf("unknown acl command %q", op)
}

func keysCmd(ctx context.Context, c *client.Client, base string, args []string, scope, prefix string, ttl int, asJSON bool, e env) error {
	op := "list"
	if len(args) > 0 {
		op = args[0]
	}
	switch op {
	case "list":
		var r struct {
			Keys []struct {
				ID        string `json:"id"`
				Scope     string `json:"scope"`
				Prefix    string `json:"prefix"`
				ExpiresAt int64  `json:"expires_at"`
			} `json:"keys"`
		}
		if err := c.Do(ctx, "GET", base+"/keys", nil, &r); err != nil {
			return err
		}
		if asJSON {
			return printJSON(e.out, r.Keys)
		}
		for _, k := range r.Keys {
			fmt.Fprintf(e.out, "%s\t%s\t%s\texpires %s\n", k.ID, k.Scope, k.Prefix, time.Unix(k.ExpiresAt, 0).UTC().Format("2006-01-02"))
		}
		return nil
	case "add":
		var r struct {
			Key struct {
				ID string `json:"id"`
			} `json:"key"`
			Secret string `json:"secret"`
		}
		if err := c.Do(ctx, "POST", base+"/keys", map[string]any{"scope": scope, "prefix": prefix, "ttl_days": ttl}, &r); err != nil {
			return err
		}
		fmt.Fprintf(e.out, "created %s (%s)\nsecret (shown once): %s\n", r.Key.ID, scope, r.Secret)
		return nil
	case "revoke", "rm":
		if len(args) < 2 {
			return errors.New("usage: cmo instances keys INSTANCE revoke KEY_ID")
		}
		if err := c.Do(ctx, "DELETE", base+"/keys/"+url.PathEscape(args[1]), nil, nil); err != nil {
			return err
		}
		fmt.Fprintf(e.out, "revoked %s\n", args[1])
		return nil
	}
	return fmt.Errorf("unknown keys command %q", op)
}

func cmdHost(ctx context.Context, args []string, e env) error {
	if len(args) == 0 {
		return errors.New("usage: cmo host init|up|down|status|logs|backup|restore|upgrade|auto-update|uninstall [--dir DIR]")
	}
	sub := args[0]
	fs := flags("host "+sub, e)
	dir := fs.String("dir", firstNonEmpty(e.getenv("CMO_HOST_DIR"), "/opt/cache-me-outside"), "install directory")
	image := fs.String("image", "", "cmod image")
	subnet := fs.String("subnet", e.getenv("CMO_SUBNET"), "Compose network subnet (CMO_SUBNET)")
	public := fs.String("public-url", "", "public https URL")
	admin := fs.String("admin-email", "", "admin email")
	port := fs.Int("port", 8080, "port published on 127.0.0.1")
	checkOnly := fs.Bool("check", false, "auto-update: only report what would be deployed")
	attempts := fs.Int("health-attempts", 30, "auto-update: health checks before rolling back")
	agent := fs.Bool("with-agent", false, "also run the node agent")
	tail := fs.Int("tail", 200, "log lines")
	purge := fs.Bool("purge", false, "uninstall: also delete data and secrets")
	yes := fs.Bool("yes", false, "confirm uninstall")
	pos, err := parseInterspersed(fs, args[1:])
	if err != nil {
		return err
	}
	h := host.Host{Dir: *dir, Run: e.runner}
	show := func(out []byte, err error) error {
		e.out.Write(out)
		return err
	}
	switch sub {
	case "init":
		wrote, err := host.Init(host.Options{Dir: *dir, Image: *image, Subnet: *subnet, Reserved: e.getenv("CMO_RESERVED_SUBNETS"), PublicURL: *public, AdminEmail: *admin, ListenPort: *port, WithAgent: *agent})
		if err != nil {
			return err
		}
		for _, w := range wrote {
			fmt.Fprintln(e.out, "wrote", w)
		}
		fmt.Fprintf(e.out, "\nNext: put Stripe/SMTP secrets in %s/secrets/, then\n  sudo install -m 644 %s/%s /etc/systemd/system/ && sudo systemctl enable --now %s\n", *dir, *dir, host.UnitName, host.UnitName)
		return nil
	case "up":
		return show(h.Up(ctx))
	case "down":
		return show(h.Down(ctx))
	case "status":
		return show(h.Status(ctx))
	case "logs":
		return show(h.Logs(ctx, *tail))
	case "backup":
		p, err := h.Backup(ctx)
		if err != nil {
			return err
		}
		fmt.Fprintln(e.out, "backup written to", p)
		return nil
	case "restore":
		if len(pos) < 1 {
			return errors.New("usage: cmo host restore ARCHIVE")
		}
		if err := h.Restore(ctx, pos[0]); err != nil {
			return err
		}
		fmt.Fprintln(e.out, "restored", pos[0])
		return nil
	case "upgrade":
		if *image == "" {
			return errors.New("usage: cmo host upgrade --image IMAGE:TAG")
		}
		if err := h.Upgrade(ctx, *image); err != nil {
			return err
		}
		fmt.Fprintln(e.out, "upgraded to", *image)
		return nil
	case "auto-update":
		return hostAutoUpdate(ctx, h, *checkOnly, *port, *attempts, e)
	case "uninstall":
		if !*yes {
			return errors.New("uninstall stops the service and removes the unit; re-run with --yes (add --purge to delete data and secrets)")
		}
		return h.Uninstall(ctx, *purge)
	}
	return fmt.Errorf("unknown host command %q", sub)
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func cmdSelfUpdate(ctx context.Context, args []string, e env) error {
	fs := flags("self-update", e)
	check := fs.Bool("check", false, "only report whether an update exists")
	if err := fs.Parse(args); err != nil {
		return err
	}
	u := &selfupdate.Updater{BaseURL: firstNonEmpty(e.getenv("CMO_RELEASE_BASE_URL"), selfupdate.DefaultBaseURL), Repo: firstNonEmpty(e.getenv("CMO_RELEASE_REPO"), selfupdate.DefaultRepo), Prefix: "v", Binary: "cmo", Current: version}
	v, newer, err := u.Check(ctx)
	if err != nil {
		return err
	}
	if !newer {
		fmt.Fprintf(e.out, "cmo %s is current\n", version)
		return nil
	}
	if *check {
		fmt.Fprintf(e.out, "update available: %s -> %s\n", version, v)
		return nil
	}
	if strings.ToLower(e.getenv("SELF_UPDATE_ENABLED")) != "true" && e.getenv("SELF_UPDATE_ENABLED") != "1" {
		return fmt.Errorf("update %s is available, but SELF_UPDATE_ENABLED is not true", v)
	}
	got, err := u.Apply(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(e.out, "updated cmo to %s\n", got)
	return nil
}
