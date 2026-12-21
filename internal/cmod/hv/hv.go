// Package hv reads node, VM and container health from hypervisor management
// APIs (Proxmox VE, VMware vCenter, Nutanix Prism Central, Xen Orchestra) so
// cmod can show the hosts behind a user's CMO nodes. Every call is read-only.
package hv

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Kinds lists the supported integrations.
var Kinds = []string{"proxmox", "vsphere", "nutanix", "xo", "hyperv"}

// Config is one saved integration. Secret is the API token or password.
type Config struct {
	Kind      string
	BaseURL   string
	User      string // proxmox: user@realm!tokenid; vsphere/nutanix: username; xo: unused
	Secret    string
	VerifyTLS bool
	MatchTag  string // guests carrying this tag (or named like a CMO node) count as CMO hosts
}

// Node is one hypervisor host.
type Node struct {
	Name     string  `json:"name"`
	Status   string  `json:"status"` // online, offline, maintenance, unknown
	CPU      float64 `json:"cpu"`    // 0..1
	MemUsed  int64   `json:"mem_used"`
	MemTotal int64   `json:"mem_total"`
	Uptime   int64   `json:"uptime"`
}

// Guest is one VM or container.
type Guest struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"` // vm or lxc
	Node     string   `json:"node"`
	Status   string   `json:"status"` // running, stopped, paused, unknown
	CPU      float64  `json:"cpu"`
	MemUsed  int64    `json:"mem_used"`
	MemTotal int64    `json:"mem_total"`
	Uptime   int64    `json:"uptime"`
	Tags     []string `json:"tags,omitempty"`
	Lock     string   `json:"lock,omitempty"`     // migrate, backup, snapshot ...
	HAState  string   `json:"ha_state,omitempty"` // started, migrate, relocate, error, fence ...
	CMO      bool     `json:"cmo"`
}

// Snapshot is what one integration reported.
type Snapshot struct {
	Nodes    []Node   `json:"nodes"`
	Guests   []Guest  `json:"guests"`
	HA       string   `json:"ha,omitempty"` // e.g. "quorate, manager active" (Proxmox)
	Warnings []string `json:"warnings"`
}

// Client fetches snapshots. AllowPrivate permits loopback and private
// addresses (self-hosted cmod next to its hypervisors); otherwise the dialer
// refuses them after DNS resolution, so a hostname cannot be used to reach
// internal services.
type Client struct {
	AllowPrivate bool
	AllowHTTP    bool
	Timeout      time.Duration
}

// ValidateURL checks a base URL before it is saved.
func (c *Client) ValidateURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("base URL must be scheme://host[:port][/path]")
	}
	if u.Scheme != "https" && !(c.AllowHTTP && u.Scheme == "http") {
		return "", errors.New("base URL must use https")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func blocked(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast()
}

func (c *Client) http(verify bool) *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second}
	if !c.AllowPrivate {
		d.Control = func(_, addr string, _ syscall.RawConn) error {
			h, _, _ := net.SplitHostPort(addr)
			if ip := net.ParseIP(h); ip != nil && blocked(ip) {
				return fmt.Errorf("address %s is private; set CMO_HYPERVISOR_ALLOW_PRIVATE=true on a self-hosted cmod", h)
			}
			return nil
		}
	}
	to := c.Timeout
	if to == 0 {
		to = 10 * time.Second
	}
	tr := &http.Transport{DialContext: d.DialContext, TLSClientConfig: &tls.Config{InsecureSkipVerify: !verify, MinVersion: tls.VersionTLS12}, Proxy: nil}
	return &http.Client{Timeout: to, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type call struct {
	hc   *http.Client
	base string
	hdr  map[string]string
	user string
	pass string
}

func (k *call) do(ctx context.Context, method, path string, body any, out any) (http.Header, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, k.base+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for h, v := range k.hdr {
		req.Header.Set(h, v)
	}
	if k.user != "" {
		req.SetBasicAuth(k.user, k.pass)
	}
	resp, err := k.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("%s %s: HTTP %d", method, path, resp.StatusCode)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			return nil, fmt.Errorf("%s %s: %v", method, path, err)
		}
	}
	return resp.Header, nil
}

// Fetch reads one integration and marks CMO guests (by tag or by a name in
// cmoNodes), then adds HA and anti-affinity warnings.
func (c *Client) Fetch(ctx context.Context, cfg Config, cmoNodes []string) (*Snapshot, error) {
	base, err := c.ValidateURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	k := &call{hc: c.http(cfg.VerifyTLS), base: base, hdr: map[string]string{}}
	var s *Snapshot
	switch cfg.Kind {
	case "proxmox":
		s, err = proxmox(ctx, k, cfg)
	case "vsphere":
		s, err = vsphere(ctx, k, cfg)
	case "nutanix":
		s, err = nutanix(ctx, k, cfg)
	case "xo":
		s, err = xo(ctx, k, cfg)
	case "hyperv":
		s, err = hyperv(ctx, k, cfg)
	default:
		return nil, fmt.Errorf("unknown kind %q", cfg.Kind)
	}
	if err != nil {
		return nil, err
	}
	mark(s, cfg.MatchTag, cmoNodes)
	return s, nil
}

func mark(s *Snapshot, tag string, cmoNodes []string) {
	if tag == "" {
		tag = "cmo"
	}
	names := map[string]bool{}
	for _, n := range cmoNodes {
		names[strings.ToLower(n)] = true
	}
	perNode := map[string][]string{}
	for i := range s.Guests {
		g := &s.Guests[i]
		for _, t := range g.Tags {
			if strings.EqualFold(strings.TrimSpace(t), tag) {
				g.CMO = true
			}
		}
		if names[strings.ToLower(g.Name)] {
			g.CMO = true
		}
		if !g.CMO {
			continue
		}
		if g.Status == "running" {
			perNode[g.Node] = append(perNode[g.Node], g.Name)
		}
		switch {
		case g.Lock == "migrate" || g.HAState == "migrate" || g.HAState == "relocate":
			s.Warnings = append(s.Warnings, g.Name+" is migrating; CMO holds alarms for it while it settles.")
		case g.HAState == "error" || g.HAState == "fence":
			s.Warnings = append(s.Warnings, g.Name+" HA state is "+g.HAState+".")
		case g.Status != "running":
			s.Warnings = append(s.Warnings, g.Name+" is "+g.Status+".")
		}
	}
	for _, n := range s.Nodes {
		if n.Status != "online" && len(perNode[n.Name]) == 0 {
			for _, g := range s.Guests {
				if g.CMO && g.Node == n.Name {
					s.Warnings = append(s.Warnings, "Host "+n.Name+" is "+n.Status+" and runs "+g.Name+".")
				}
			}
		}
	}
	keys := make([]string, 0, len(perNode))
	for n := range perNode {
		keys = append(keys, n)
	}
	sort.Strings(keys)
	for _, n := range keys {
		if gs := perNode[n]; len(gs) > 1 {
			sort.Strings(gs)
			s.Warnings = append(s.Warnings, "Anti-affinity: "+strings.Join(gs, ", ")+" all run on host "+n+". Spread primaries and replicas across hosts.")
		}
	}
	if s.Warnings == nil {
		s.Warnings = []string{}
	}
}
