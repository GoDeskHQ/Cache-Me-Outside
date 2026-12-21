package compat

import (
	"context"
	"crypto/tls"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/resp"
)

// Check is one protocol parity check.
type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// Report summarises what a server supports.
type Report struct {
	Addr     string   `json:"addr"`
	Engine   string   `json:"engine"`
	Version  string   `json:"version"`
	Protocol int      `json:"protocol"`
	TLS      bool     `json:"tls"`
	Cluster  bool     `json:"cluster"`
	Modules  []string `json:"modules"`
	Commands int64    `json:"commands"`
	Checks   []Check  `json:"checks"`
}

// ProbeOptions controls the probe connection.
type ProbeOptions struct {
	Addr       string
	Username   string
	Password   string
	TLS        bool
	ServerName string
	Timeout    time.Duration
}

func do(c *resp.Conn, args ...string) (any, error) {
	v, err := c.Do(args...)
	if err != nil {
		return nil, err
	}
	if e, ok := v.(resp.Error); ok {
		return nil, e
	}
	return v, nil
}

// Probe connects and runs read-only checks: PING, HELLO 3, INFO, COMMAND
// COUNT, CLIENT SETNAME, ACL WHOAMI, MODULE LIST and CLUSTER INFO. It never
// writes keys.
func Probe(ctx context.Context, o ProbeOptions) (*Report, error) {
	if o.Timeout <= 0 {
		o.Timeout = 5 * time.Second
	}
	ro := resp.Options{Addr: o.Addr, Username: o.Username, Password: o.Password, Timeout: o.Timeout}
	if o.TLS {
		host := o.ServerName
		if host == "" {
			host = strings.Split(o.Addr, ":")[0]
		}
		ro.TLS = &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	}
	c, err := resp.Dial(ctx, ro)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	rep := &Report{Addr: o.Addr, TLS: o.TLS, Protocol: 2, Modules: []string{}}
	add := func(name string, ok bool, detail string) { rep.Checks = append(rep.Checks, Check{name, ok, detail}) }

	v, err := do(c, "PING")
	add("PING", err == nil && fmt.Sprint(v) == "PONG", errDetail(err))
	if err != nil {
		return rep, nil
	}
	if v, err := do(c, "HELLO", "3"); err == nil {
		if m, ok := v.(map[string]any); ok {
			rep.Protocol = 3
			add("RESP3 (HELLO 3)", true, fmt.Sprintf("server %v %v", m["server"], m["version"]))
		} else {
			add("RESP3 (HELLO 3)", false, "HELLO did not return a map")
		}
	} else {
		add("RESP3 (HELLO 3)", false, errDetail(err))
	}
	if v, err := do(c, "INFO", "server"); err == nil {
		info := resp.ParseInfo(fmt.Sprint(v))
		rep.Version = info["redis_version"]
		rep.Engine = "redis-compatible"
		if s := info["server_name"]; s != "" {
			rep.Engine = s
		}
		if vv := info["valkey_version"]; vv != "" {
			rep.Version, rep.Engine = vv, "valkey-compatible"
		}
		add("INFO", true, "version "+rep.Version)
	} else {
		add("INFO", false, errDetail(err))
	}
	if v, err := do(c, "COMMAND", "COUNT"); err == nil {
		rep.Commands, _ = v.(int64)
		add("COMMAND COUNT", rep.Commands > 0, fmt.Sprintf("%d commands", rep.Commands))
	} else {
		add("COMMAND COUNT", false, errDetail(err))
	}
	_, err = do(c, "CLIENT", "SETNAME", "cmo-compat-probe")
	add("CLIENT SETNAME", err == nil, errDetail(err))
	if v, err := do(c, "ACL", "WHOAMI"); err == nil {
		add("ACL users", true, "signed in as "+fmt.Sprint(v))
	} else {
		add("ACL users", false, errDetail(err))
	}
	if v, err := do(c, "MODULE", "LIST"); err == nil {
		for _, m := range asList(v) {
			if name := moduleName(m); name != "" {
				rep.Modules = append(rep.Modules, name)
			}
		}
		sort.Strings(rep.Modules)
		add("MODULE LIST", true, strings.Join(rep.Modules, ", "))
	} else {
		add("MODULE LIST", false, errDetail(err))
	}
	if v, err := do(c, "CLUSTER", "INFO"); err == nil {
		rep.Cluster = strings.Contains(fmt.Sprint(v), "cluster_enabled:1") || strings.Contains(fmt.Sprint(v), "cluster_state:ok")
		add("Cluster mode", true, map[bool]string{true: "enabled", false: "standalone"}[rep.Cluster])
	} else {
		add("Cluster mode", true, "standalone")
	}
	add("TLS", true, map[bool]string{true: "encrypted connection", false: "plaintext (use TLS outside a private network)"}[o.TLS])
	return rep, nil
}

func errDetail(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

// moduleName reads "name" from a MODULE LIST entry (RESP2 flat list or RESP3 map).
func moduleName(v any) string {
	switch m := v.(type) {
	case map[string]any:
		return fmt.Sprint(m["name"])
	case []any:
		for i := 0; i+1 < len(m); i += 2 {
			if fmt.Sprint(m[i]) == "name" {
				return fmt.Sprint(m[i+1])
			}
		}
	}
	return ""
}

// ModuleCapabilities summarises which Cache Me Outside module families are loaded.
type ModuleCapabilities struct {
	JSON       bool `json:"json"`
	Bloom      bool `json:"bloom"`
	Search     bool `json:"search"`
	Vector     bool `json:"vector"`
	TimeSeries bool `json:"timeseries"`
}

// ModuleParity classifies loaded MODULE LIST names into CMO module families.
func (r *Report) ModuleParity() ModuleCapabilities {
	var caps ModuleCapabilities
	if r == nil {
		return caps
	}
	for _, raw := range r.Modules {
		name := strings.ToLower(strings.TrimSpace(raw))
		switch {
		case name == "json" || name == "rejson" || strings.Contains(name, "json"):
			caps.JSON = true
		case name == "bf" || name == "bloom" || strings.Contains(name, "bloom"):
			caps.Bloom = true
		case name == "search" || name == "ft" || strings.Contains(name, "search"):
			caps.Search = true
			caps.Vector = true
		case name == "vector" || strings.Contains(name, "vset"):
			caps.Vector = true
		case name == "timeseries" || name == "ts" || strings.Contains(name, "timeseries"):
			caps.TimeSeries = true
		}
	}
	return caps
}
