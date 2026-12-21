package hv

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Proxmox VE: GET /api2/json/cluster/resources and /cluster/ha/status/current
// with an API token (Authorization: PVEAPIToken=user@realm!tokenid=secret).
// A token with the PVEAuditor role is enough.
func proxmox(ctx context.Context, k *call, cfg Config) (*Snapshot, error) {
	k.hdr["Authorization"] = "PVEAPIToken=" + cfg.User + "=" + cfg.Secret
	var res struct {
		Data []struct {
			Type    string  `json:"type"`
			ID      string  `json:"id"`
			Node    string  `json:"node"`
			Name    string  `json:"name"`
			Status  string  `json:"status"`
			CPU     float64 `json:"cpu"`
			Mem     int64   `json:"mem"`
			MaxMem  int64   `json:"maxmem"`
			Uptime  int64   `json:"uptime"`
			Tags    string  `json:"tags"`
			Lock    string  `json:"lock"`
			HAState string  `json:"hastate"`
			VMID    int     `json:"vmid"`
		} `json:"data"`
	}
	if _, err := k.do(ctx, "GET", "/api2/json/cluster/resources", nil, &res); err != nil {
		return nil, err
	}
	s := &Snapshot{Nodes: []Node{}, Guests: []Guest{}}
	for _, r := range res.Data {
		switch r.Type {
		case "node":
			st := r.Status
			if st != "online" && st != "offline" {
				st = "unknown"
			}
			s.Nodes = append(s.Nodes, Node{Name: r.Node, Status: st, CPU: r.CPU, MemUsed: r.Mem, MemTotal: r.MaxMem, Uptime: r.Uptime})
		case "qemu", "lxc":
			kind := "vm"
			if r.Type == "lxc" {
				kind = "lxc"
			}
			var tags []string
			for _, t := range strings.FieldsFunc(r.Tags, func(c rune) bool { return c == ';' || c == ',' || c == ' ' }) {
				tags = append(tags, t)
			}
			s.Guests = append(s.Guests, Guest{ID: strconv.Itoa(r.VMID), Name: r.Name, Kind: kind, Node: r.Node, Status: r.Status, CPU: r.CPU, MemUsed: r.Mem, MemTotal: r.MaxMem, Uptime: r.Uptime, Tags: tags, Lock: r.Lock, HAState: r.HAState})
		}
	}
	var ha struct {
		Data []struct {
			Type    string `json:"type"`
			SID     string `json:"sid"`
			State   string `json:"state"`
			Status  string `json:"status"`
			Quorate int    `json:"quorate"`
		} `json:"data"`
	}
	if _, err := k.do(ctx, "GET", "/api2/json/cluster/ha/status/current", nil, &ha); err == nil {
		byID := map[string]string{}
		parts := []string{}
		for _, h := range ha.Data {
			switch h.Type {
			case "quorum":
				if h.Quorate == 1 {
					parts = append(parts, "quorate")
				} else {
					parts = append(parts, "NOT quorate")
					s.Warnings = append(s.Warnings, "Proxmox cluster is not quorate; HA cannot recover guests.")
				}
			case "master":
				parts = append(parts, "manager "+firstWord(h.Status))
			case "service":
				byID[strings.TrimPrefix(strings.TrimPrefix(h.SID, "vm:"), "ct:")] = h.State
			}
		}
		for i := range s.Guests {
			if st, ok := byID[s.Guests[i].ID]; ok {
				s.Guests[i].HAState = st
			}
		}
		s.HA = strings.Join(parts, ", ")
	}
	return s, nil
}

func firstWord(s string) string {
	if f := strings.Fields(s); len(f) > 1 {
		return f[1]
	}
	return s
}

// VMware vCenter (vSphere Automation REST): POST /api/session with basic auth,
// then GET /api/vcenter/host and /api/vcenter/vm. A read-only role is enough.
func vsphere(ctx context.Context, k *call, cfg Config) (*Snapshot, error) {
	k.user, k.pass = cfg.User, cfg.Secret
	var token string
	if _, err := k.do(ctx, "POST", "/api/session", nil, &token); err != nil {
		return nil, err
	}
	k.user, k.pass = "", ""
	k.hdr["vmware-api-session-id"] = token
	defer k.do(context.WithoutCancel(ctx), "DELETE", "/api/session", nil, nil) //nolint:errcheck
	var hosts []struct {
		Host            string `json:"host"`
		Name            string `json:"name"`
		ConnectionState string `json:"connection_state"`
		PowerState      string `json:"power_state"`
	}
	if _, err := k.do(ctx, "GET", "/api/vcenter/host", nil, &hosts); err != nil {
		return nil, err
	}
	s := &Snapshot{Nodes: []Node{}, Guests: []Guest{}}
	hostName := map[string]string{}
	for _, h := range hosts {
		st := "online"
		if h.ConnectionState != "CONNECTED" || h.PowerState != "POWERED_ON" {
			st = "offline"
		}
		hostName[h.Host] = h.Name
		s.Nodes = append(s.Nodes, Node{Name: h.Name, Status: st})
	}
	for hid, hn := range hostName {
		var vms []struct {
			VM         string `json:"vm"`
			Name       string `json:"name"`
			PowerState string `json:"power_state"`
			MemMiB     int64  `json:"memory_size_MiB"`
		}
		if _, err := k.do(ctx, "GET", "/api/vcenter/vm?hosts="+hid, nil, &vms); err != nil {
			return nil, err
		}
		for _, v := range vms {
			s.Guests = append(s.Guests, Guest{ID: v.VM, Name: v.Name, Kind: "vm", Node: hn, Status: power(v.PowerState), MemTotal: v.MemMiB << 20})
		}
	}
	return s, nil
}

func power(p string) string {
	switch strings.ToUpper(p) {
	case "POWERED_ON", "ON", "RUNNING":
		return "running"
	case "POWERED_OFF", "OFF", "HALTED":
		return "stopped"
	case "SUSPENDED", "PAUSED":
		return "paused"
	}
	return "unknown"
}

// Nutanix Prism Central v3: POST /api/nutanix/v3/hosts/list and /vms/list
// with basic auth. A Viewer role is enough.
func nutanix(ctx context.Context, k *call, cfg Config) (*Snapshot, error) {
	k.user, k.pass = cfg.User, cfg.Secret
	var hosts struct {
		Entities []struct {
			Metadata struct {
				UUID string `json:"uuid"`
			} `json:"metadata"`
			Status struct {
				Name      string `json:"name"`
				Resources struct {
					MemCapacityMiB int64  `json:"memory_capacity_mib"`
					State          string `json:"state"`
				} `json:"resources"`
			} `json:"status"`
		} `json:"entities"`
	}
	if _, err := k.do(ctx, "POST", "/api/nutanix/v3/hosts/list", map[string]any{"kind": "host", "length": 500}, &hosts); err != nil {
		return nil, err
	}
	s := &Snapshot{Nodes: []Node{}, Guests: []Guest{}}
	byUUID := map[string]string{}
	for _, h := range hosts.Entities {
		byUUID[h.Metadata.UUID] = h.Status.Name
		st := "online"
		if x := strings.ToUpper(h.Status.Resources.State); x != "" && x != "NORMAL" && x != "COMPLETE" {
			st = "maintenance"
		}
		s.Nodes = append(s.Nodes, Node{Name: h.Status.Name, Status: st, MemTotal: h.Status.Resources.MemCapacityMiB << 20})
	}
	var vms struct {
		Entities []struct {
			Metadata struct {
				UUID       string            `json:"uuid"`
				Categories map[string]string `json:"categories"`
			} `json:"metadata"`
			Status struct {
				Name      string `json:"name"`
				Resources struct {
					PowerState    string `json:"power_state"`
					MemorySizeMiB int64  `json:"memory_size_mib"`
					HostReference struct {
						UUID string `json:"uuid"`
					} `json:"host_reference"`
				} `json:"resources"`
			} `json:"status"`
		} `json:"entities"`
	}
	if _, err := k.do(ctx, "POST", "/api/nutanix/v3/vms/list", map[string]any{"kind": "vm", "length": 500}, &vms); err != nil {
		return nil, err
	}
	for _, v := range vms.Entities {
		var tags []string
		for ck, cv := range v.Metadata.Categories {
			tags = append(tags, cv, ck+":"+cv)
		}
		s.Guests = append(s.Guests, Guest{ID: v.Metadata.UUID, Name: v.Status.Name, Kind: "vm", Node: byUUID[v.Status.Resources.HostReference.UUID], Status: power(v.Status.Resources.PowerState), MemTotal: v.Status.Resources.MemorySizeMiB << 20, Tags: tags})
	}
	return s, nil
}

// Xen Orchestra REST API (XCP-ng, Citrix Hypervisor): GET /rest/v0/hosts and
// /rest/v0/vms with the authenticationToken cookie. A read-only token is enough.
func xo(ctx context.Context, k *call, cfg Config) (*Snapshot, error) {
	k.hdr["Cookie"] = "authenticationToken=" + cfg.Secret
	var hosts []struct {
		UUID       string `json:"uuid"`
		Name       string `json:"name_label"`
		PowerState string `json:"power_state"`
	}
	if _, err := k.do(ctx, "GET", "/rest/v0/hosts?fields=uuid,name_label,power_state", nil, &hosts); err != nil {
		return nil, err
	}
	s := &Snapshot{Nodes: []Node{}, Guests: []Guest{}}
	byUUID := map[string]string{}
	for _, h := range hosts {
		byUUID[h.UUID] = h.Name
		st := "offline"
		if strings.EqualFold(h.PowerState, "Running") {
			st = "online"
		}
		s.Nodes = append(s.Nodes, Node{Name: h.Name, Status: st})
	}
	var vms []struct {
		UUID       string   `json:"uuid"`
		Name       string   `json:"name_label"`
		PowerState string   `json:"power_state"`
		Container  string   `json:"$container"`
		Tags       []string `json:"tags"`
	}
	if _, err := k.do(ctx, "GET", "/rest/v0/vms?fields=uuid,name_label,power_state,$container,tags", nil, &vms); err != nil {
		return nil, err
	}
	for _, v := range vms {
		s.Guests = append(s.Guests, Guest{ID: v.UUID, Name: v.Name, Kind: "vm", Node: byUUID[v.Container], Status: power(v.PowerState), Tags: v.Tags})
	}
	return s, nil
}

// hyperv reads a read-only JSON snapshot from the Cache Me Outside Hyper-V
// monitoring bridge (deploy/vm/hyperv-monitor.ps1) or a compatible SCVMM /
// Failover Cluster HTTP proxy at GET /api/v1/snapshot.
func hyperv(ctx context.Context, k *call, cfg Config) (*Snapshot, error) {
	if cfg.User != "" {
		k.user, k.pass = cfg.User, cfg.Secret
	} else if cfg.Secret != "" {
		k.hdr["Authorization"] = "Bearer " + cfg.Secret
	}
	var payload struct {
		Cluster struct {
			Name   string `json:"name"`
			Quorum string `json:"quorum"`
		} `json:"cluster"`
		Nodes []struct {
			Name     string  `json:"name"`
			Status   string  `json:"status"`
			CPU      float64 `json:"cpu"`
			MemUsed  int64   `json:"mem_used"`
			MemTotal int64   `json:"mem_total"`
			Uptime   int64   `json:"uptime"`
		} `json:"nodes"`
		VMs []struct {
			ID            string   `json:"id"`
			Name          string   `json:"name"`
			Node          string   `json:"node"`
			Status        string   `json:"status"`
			CPU           float64  `json:"cpu"`
			MemUsed       int64    `json:"mem_used"`
			MemTotal      int64    `json:"mem_total"`
			Uptime        int64    `json:"uptime"`
			Tags          []string `json:"tags"`
			Lock          string   `json:"lock"`
			HAState       string   `json:"ha_state"`
			VHDXFreeBytes int64    `json:"vhdx_free_bytes"`
			VHDXSizeBytes int64    `json:"vhdx_size_bytes"`
		} `json:"vms"`
		Warnings []string `json:"warnings"`
	}
	if _, err := k.do(ctx, "GET", "/api/v1/snapshot", nil, &payload); err != nil {
		return nil, err
	}
	s := &Snapshot{Warnings: append([]string(nil), payload.Warnings...)}
	if payload.Cluster.Quorum != "" {
		if payload.Cluster.Name != "" {
			s.HA = payload.Cluster.Name + ": " + payload.Cluster.Quorum
		} else {
			s.HA = payload.Cluster.Quorum
		}
	}
	for _, n := range payload.Nodes {
		s.Nodes = append(s.Nodes, Node{
			Name:     n.Name,
			Status:   hypervNodeStatus(n.Status),
			CPU:      clamp01(n.CPU),
			MemUsed:  n.MemUsed,
			MemTotal: n.MemTotal,
			Uptime:   n.Uptime,
		})
	}
	for _, v := range payload.VMs {
		g := Guest{
			ID:       v.ID,
			Name:     v.Name,
			Kind:     "vm",
			Node:     v.Node,
			Status:   hypervVMStatus(v.Status),
			CPU:      clamp01(v.CPU),
			MemUsed:  v.MemUsed,
			MemTotal: v.MemTotal,
			Uptime:   v.Uptime,
			Tags:     v.Tags,
			Lock:     strings.ToLower(strings.TrimSpace(v.Lock)),
			HAState:  strings.ToLower(strings.TrimSpace(v.HAState)),
		}
		s.Guests = append(s.Guests, g)
		if v.VHDXSizeBytes > 0 && v.VHDXFreeBytes >= 0 {
			freePct := float64(v.VHDXFreeBytes) / float64(v.VHDXSizeBytes)
			if freePct < 0.15 || v.VHDXFreeBytes < (2<<30) {
				s.Warnings = append(s.Warnings, fmt.Sprintf("VHDX headroom low on %s: %.1f%% free (%d MiB)", v.Name, freePct*100, v.VHDXFreeBytes>>20))
			}
		}
	}
	return s, nil
}

func hypervNodeStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "up", "online", "running", "ok":
		return "online"
	case "paused", "draining", "maintenance":
		return "maintenance"
	case "down", "offline", "stopped":
		return "offline"
	default:
		return "unknown"
	}
}

func hypervVMStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "running", "on", "starting":
		return "running"
	case "off", "stopped", "saved", "stopping":
		return "stopped"
	case "paused", "suspended":
		return "paused"
	default:
		return "unknown"
	}
}

func clamp01(v float64) float64 {
	if v > 1.0 && v <= 100.0 {
		v = v / 100.0
	}
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
