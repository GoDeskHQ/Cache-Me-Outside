package hv

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewTLSServer(h)
	t.Cleanup(s.Close)
	return s
}

func js(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }

var cl = &Client{AllowPrivate: true}

func TestProxmox(t *testing.T) {
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "PVEAPIToken=mon@pve!cmo=sekret" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api2/json/cluster/resources":
			js(w, map[string]any{"data": []map[string]any{
				{"type": "node", "node": "pve1", "status": "online", "cpu": 0.1, "mem": 1 << 30, "maxmem": 8 << 30},
				{"type": "node", "node": "pve2", "status": "offline"},
				{"type": "qemu", "vmid": 101, "name": "cmo-a", "node": "pve1", "status": "running", "tags": "cmo;prod"},
				{"type": "lxc", "vmid": 102, "name": "cmo-b", "node": "pve1", "status": "running", "tags": "cmo"},
				{"type": "qemu", "vmid": 103, "name": "web", "node": "pve2", "status": "stopped"},
				{"type": "lxc", "vmid": 104, "name": "node-c", "node": "pve2", "status": "running", "lock": "migrate"},
				{"type": "storage", "id": "storage/pve1/local"},
			}})
		case "/api2/json/cluster/ha/status/current":
			js(w, map[string]any{"data": []map[string]any{
				{"type": "quorum", "quorate": 1}, {"type": "master", "status": "pve1 (active, Mon Dec 14)"},
				{"type": "service", "sid": "vm:101", "state": "started"}, {"type": "service", "sid": "ct:104", "state": "migrate"},
			}})
		default:
			w.WriteHeader(404)
		}
	})
	snap, err := cl.Fetch(context.Background(), Config{Kind: "proxmox", BaseURL: s.URL, User: "mon@pve!cmo", Secret: "sekret"}, []string{"node-c"})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Nodes) != 2 || len(snap.Guests) != 4 || snap.HA != "quorate, manager active," && !strings.HasPrefix(snap.HA, "quorate, manager") {
		t.Fatalf("%+v", snap)
	}
	cmo := 0
	for _, g := range snap.Guests {
		if g.CMO {
			cmo++
		}
		if g.ID == "101" && (g.HAState != "started" || g.Kind != "vm") {
			t.Fatalf("101: %+v", g)
		}
		if g.ID == "102" && g.Kind != "lxc" {
			t.Fatalf("102: %+v", g)
		}
	}
	if cmo != 3 {
		t.Fatalf("cmo guests %d", cmo)
	}
	w := strings.Join(snap.Warnings, "\n")
	for _, want := range []string{"Anti-affinity: cmo-a, cmo-b all run on host pve1", "node-c is migrating"} {
		if !strings.Contains(w, want) {
			t.Fatalf("missing %q in %s", want, w)
		}
	}
	if _, err := cl.Fetch(context.Background(), Config{Kind: "proxmox", BaseURL: s.URL, User: "mon@pve!cmo", Secret: "wrong"}, nil); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("bad token: %v", err)
	}
}

func TestVSphere(t *testing.T) {
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/session" && r.Method == "POST":
			if u, p, ok := r.BasicAuth(); !ok || u != "ro@vsphere.local" || p != "pw" {
				w.WriteHeader(401)
				return
			}
			js(w, "tok123")
		case r.URL.Path == "/api/session":
			w.WriteHeader(204)
		case r.Header.Get("vmware-api-session-id") != "tok123":
			w.WriteHeader(401)
		case r.URL.Path == "/api/vcenter/host":
			js(w, []map[string]any{{"host": "host-1", "name": "esx1", "connection_state": "CONNECTED", "power_state": "POWERED_ON"}, {"host": "host-2", "name": "esx2", "connection_state": "NOT_RESPONDING", "power_state": "POWERED_ON"}})
		case r.URL.Path == "/api/vcenter/vm" && r.URL.Query().Get("hosts") == "host-1":
			js(w, []map[string]any{{"vm": "vm-1", "name": "cmo-1", "power_state": "POWERED_ON", "memory_size_MiB": 4096}})
		case r.URL.Path == "/api/vcenter/vm":
			js(w, []map[string]any{{"vm": "vm-2", "name": "cmo-2", "power_state": "POWERED_OFF"}})
		}
	})
	snap, err := cl.Fetch(context.Background(), Config{Kind: "vsphere", BaseURL: s.URL, User: "ro@vsphere.local", Secret: "pw"}, []string{"cmo-1", "cmo-2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Nodes) != 2 || len(snap.Guests) != 2 || !strings.Contains(strings.Join(snap.Warnings, " "), "cmo-2 is stopped") {
		t.Fatalf("%+v", snap)
	}
}

func TestNutanixAndXO(t *testing.T) {
	n := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if u, _, _ := r.BasicAuth(); u != "viewer" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/nutanix/v3/hosts/list":
			js(w, map[string]any{"entities": []map[string]any{{"metadata": map[string]any{"uuid": "h1"}, "status": map[string]any{"name": "ahv1", "resources": map[string]any{"memory_capacity_mib": 65536}}}}})
		case "/api/nutanix/v3/vms/list":
			js(w, map[string]any{"entities": []map[string]any{{"metadata": map[string]any{"uuid": "v1", "categories": map[string]string{"App": "cmo"}}, "status": map[string]any{"name": "cache-a", "resources": map[string]any{"power_state": "ON", "host_reference": map[string]any{"uuid": "h1"}}}}}})
		}
	})
	snap, err := cl.Fetch(context.Background(), Config{Kind: "nutanix", BaseURL: n.URL, User: "viewer", Secret: "x"}, nil)
	if err != nil || len(snap.Guests) != 1 || !snap.Guests[0].CMO || snap.Guests[0].Node != "ahv1" || snap.Guests[0].Status != "running" {
		t.Fatalf("%v %+v", err, snap)
	}
	x := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if c, _ := r.Cookie("authenticationToken"); c == nil || c.Value != "xotok" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/rest/v0/hosts":
			js(w, []map[string]any{{"uuid": "x1", "name_label": "xcp1", "power_state": "Running"}})
		case "/rest/v0/vms":
			js(w, []map[string]any{{"uuid": "a", "name_label": "cmo-x", "power_state": "Running", "$container": "x1", "tags": []string{"cmo"}}})
		}
	})
	snap, err = cl.Fetch(context.Background(), Config{Kind: "xo", BaseURL: x.URL, Secret: "xotok"}, nil)
	if err != nil || len(snap.Nodes) != 1 || snap.Nodes[0].Status != "online" || !snap.Guests[0].CMO || snap.Guests[0].Node != "xcp1" {
		t.Fatalf("%v %+v", err, snap)
	}
}

func TestURLAndPrivateGuard(t *testing.T) {
	c := &Client{}
	for _, bad := range []string{"http://pve.example:8006", "ftp://x", "https://u:p@x", "https://x/?a=1", "nope"} {
		if _, err := c.ValidateURL(bad); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	if u, err := c.ValidateURL("https://pve.example:8006/"); err != nil || u != "https://pve.example:8006" {
		t.Fatal(u, err)
	}
	s := serve(t, func(w http.ResponseWriter, r *http.Request) { js(w, map[string]any{"data": []any{}}) })
	if _, err := c.Fetch(context.Background(), Config{Kind: "proxmox", BaseURL: s.URL}, nil); err == nil || !strings.Contains(err.Error(), "private") {
		t.Fatalf("loopback allowed: %v", err)
	}
}

func TestHyperVSnapshotAndWarnings(t *testing.T) {
	h := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer hv-secret-token" {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path != "/api/v1/snapshot" {
			w.WriteHeader(404)
			return
		}
		js(w, map[string]any{
			"cluster": map[string]any{"name": "hv-prod-01", "quorum": "quorate, 2/2 nodes up"},
			"nodes": []map[string]any{
				{"name": "hv-host-a", "status": "Up", "cpu": 34.0, "mem_used": 16 << 30, "mem_total": 64 << 30, "uptime": 86400},
				{"name": "hv-host-b", "status": "Paused", "cpu": 0.12, "mem_used": 8 << 30, "mem_total": 64 << 30, "uptime": 43200},
			},
			"vms": []map[string]any{
				{
					"id": "vm-1", "name": "cmo-primary", "node": "hv-host-a", "status": "Running",
					"cpu": 0.25, "mem_used": 4 << 30, "mem_total": 8 << 30, "uptime": 7200,
					"tags": []string{"cmo", "prod"}, "ha_state": "started",
					"vhdx_free_bytes": 1 << 30, "vhdx_size_bytes": 20 << 30,
				},
				{
					"id": "vm-2", "name": "cmo-replica", "node": "hv-host-a", "status": "Running",
					"cpu": 0.15, "mem_used": 4 << 30, "mem_total": 8 << 30, "uptime": 7200,
					"tags": []string{"cmo"}, "lock": "migrate",
					"vhdx_free_bytes": 15 << 30, "vhdx_size_bytes": 20 << 30,
				},
			},
		})
	})
	cl := &Client{AllowPrivate: true, AllowHTTP: true}
	snap, err := cl.Fetch(context.Background(), Config{Kind: "hyperv", BaseURL: h.URL, Secret: "hv-secret-token"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if snap.HA != "hv-prod-01: quorate, 2/2 nodes up" {
		t.Fatalf("unexpected HA: %q", snap.HA)
	}
	if len(snap.Nodes) != 2 || snap.Nodes[0].Status != "online" || snap.Nodes[1].Status != "maintenance" {
		t.Fatalf("nodes: %+v", snap.Nodes)
	}
	if snap.Nodes[0].CPU < 0.33 || snap.Nodes[0].CPU > 0.35 {
		t.Fatalf("cpu normalization failed: %v", snap.Nodes[0].CPU)
	}
	if len(snap.Guests) != 2 || !snap.Guests[0].CMO || !snap.Guests[1].CMO {
		t.Fatalf("guests: %+v", snap.Guests)
	}
	joined := strings.Join(snap.Warnings, "\n")
	for _, want := range []string{"VHDX headroom low on cmo-primary", "cmo-replica is migrating", "Anti-affinity:"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing warning %q in %v", want, snap.Warnings)
		}
	}
	if _, err := cl.Fetch(context.Background(), Config{Kind: "hyperv", BaseURL: h.URL, Secret: "wrong"}, nil); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("expected 401, got %v", err)
	}
}
