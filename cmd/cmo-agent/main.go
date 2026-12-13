// Command cmo-agent is the Cache Me Outside node agent.
//
// Environment:
//
//	CMO_SERVER_URL     cmod base URL (required)
//	CMO_NODE_TOKEN     node token (or CMO_NODE_TOKEN_FILE)
//	CMO_NODE_NAME      this node's name (default: hostname)
//	CMO_AGENT_TARGETS  JSON file: instance id -> {addr, username, password_file, start_cmd, stop_cmd}
//	CMO_AGENT_STATE    directory for per-instance runtime config (default /var/lib/cmo-agent)
//	CMO_AGENT_INTERVAL reconcile interval (default 15s)
//	CMO_ENCRYPTOGLYPH_URL  key service URL handed to instances with encryption at rest
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/agent"
)

var version = "dev"

func env(k, def string) string {
	if v := os.Getenv(k + "_FILE"); v != "" {
		if b, err := os.ReadFile(v); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println(version)
		return
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	host, _ := os.Hostname()
	cfg := agent.Config{
		ServerURL: env("CMO_SERVER_URL", ""), NodeToken: env("CMO_NODE_TOKEN", ""), NodeName: env("CMO_NODE_NAME", strings.ToLower(host)),
		Version: version, StateDir: env("CMO_AGENT_STATE", "/var/lib/cmo-agent"), EncryptoglyphURL: env("CMO_ENCRYPTOGLYPH_URL", ""),
	}
	cfg.Interval, _ = time.ParseDuration(env("CMO_AGENT_INTERVAL", "15s"))
	if cfg.ServerURL == "" || cfg.NodeToken == "" {
		log.Error("CMO_SERVER_URL and CMO_NODE_TOKEN are required")
		os.Exit(2)
	}
	if !strings.HasPrefix(cfg.ServerURL, "https://") && !strings.HasPrefix(cfg.ServerURL, "http://127.0.0.1") && !strings.HasPrefix(cfg.ServerURL, "http://localhost") {
		log.Error("CMO_SERVER_URL must use https (plain http only for localhost)")
		os.Exit(2)
	}
	targets := map[string]agent.Target{}
	if p := env("CMO_AGENT_TARGETS", ""); p != "" {
		t, err := agent.LoadTargets(p)
		if err != nil {
			log.Error("targets", "err", err)
			os.Exit(2)
		}
		targets = t
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	a := &agent.Agent{Cfg: cfg, Prov: &agent.RedisProvider{Targets: targets}, Log: log}
	log.Info("cmo-agent starting", "node", cfg.NodeName, "instances", len(targets))
	_ = a.Run(ctx)
}
