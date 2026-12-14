package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/config"
)

func TestHypervisorIntegrations(t *testing.T) {
	pve := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "PVEAPIToken=mon@pve!cmo=tok-secret-value" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api2/json/cluster/resources":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{
				{"type": "node", "node": "pve1", "status": "online"},
				{"type": "lxc", "vmid": 201, "name": "cache-1", "node": "pve1", "status": "running", "tags": "cmo"},
				{"type": "qemu", "vmid": 202, "name": "web", "node": "pve1", "status": "running"},
			}})
		case "/api2/json/cluster/ha/status/current":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"type": "quorum", "quorate": 1}, {"type": "service", "sid": "ct:201", "state": "started"}}})
		}
	}))
	defer pve.Close()
	e := newEnv(t, func(c *config.Config) { c.MemoryKey = "test-memory-key"; c.HypervisorAllowPrivate = true })
	u := e.user("hv@example.com")
	bad := u.do("POST", "/api/monitoring/hypervisors", map[string]any{"kind": "proxmox", "name": "lab", "base_url": "http://x.example", "user": "a", "secret": "b"})
	bad.want(t, 400)
	c := u.do("POST", "/api/monitoring/hypervisors", map[string]any{"kind": "proxmox", "name": "lab", "base_url": pve.URL, "user": "mon@pve!cmo", "secret": "tok-secret-value", "verify_tls": false}).want(t, 201)
	id, _ := c.m["id"].(string)
	l := u.do("GET", "/api/monitoring/hypervisors", nil).want(t, 200)
	if strings.Contains(l.raw, "tok-secret-value") || strings.Contains(c.raw, "tok-secret-value") || strings.Contains(l.raw, "hv:v1:") {
		t.Fatal("secret leaked")
	}
	st := u.do("GET", "/api/monitoring/hypervisors/status", nil).want(t, 200)
	if !strings.Contains(st.raw, `"status":"ok"`) || !strings.Contains(st.raw, "cache-1") || strings.Contains(st.raw, `"name":"web"`) || !strings.Contains(st.raw, "quorate") || !strings.Contains(st.raw, `"other_guests":1`) {
		t.Fatalf("status: %s", st.raw)
	}
	// Another user cannot see or delete it; the admin sees it without secrets.
	o := e.user("other@example.com")
	o.do("DELETE", "/api/monitoring/hypervisors/"+id, nil).want(t, 404)
	if r := o.do("GET", "/api/monitoring/hypervisors", nil).want(t, 200); strings.Contains(r.raw, id) {
		t.Fatal("cross-user leak")
	}
	o.do("GET", "/api/admin/hypervisors", nil).want(t, 403)
	a := e.user("admin@cachemeoutside.co")
	ad := a.do("GET", "/api/admin/hypervisors", nil).want(t, 200)
	if !strings.Contains(ad.raw, "hv@example.com") || strings.Contains(ad.raw, "tok-secret-value") || !strings.Contains(ad.raw, `"last_status":"ok"`) {
		t.Fatalf("admin: %s", ad.raw)
	}
	u.do("DELETE", "/api/monitoring/hypervisors/"+id, nil).want(t, 204)
	// Without a memory key, secrets are refused rather than stored in clear.
	e2 := newEnv(t, nil)
	e2.user("z@example.com").do("POST", "/api/monitoring/hypervisors", map[string]any{"kind": "xo", "name": "x", "base_url": "https://xo.example", "secret": "s"}).want(t, 409)
}
