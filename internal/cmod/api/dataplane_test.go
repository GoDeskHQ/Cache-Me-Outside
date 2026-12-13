package api

import (
	"net"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/config"
)

func TestDataPlaneGuards(t *testing.T) {
	e := newEnv(t, nil)
	u := e.user("dp@example.com")
	other := e.user("dp-other@example.com")
	id := u.do("POST", "/api/instances", map[string]any{"name": "dp-guard"}).want(t, 201).m["id"].(string)
	base := "/api/instances/" + id
	// Not the owner: every data-plane route is a 404.
	other.do("POST", base+"/compat", nil).want(t, 404)
	other.do("POST", base+"/migrate", map[string]any{"source_uri": "redis://example.com:6379"}).want(t, 404)
	other.do("GET", base+"/data/keys", nil).want(t, 404)
	other.do("GET", base+"/data/key?key=a", nil).want(t, 404)
	other.do("DELETE", base+"/data/key?key=a", nil).want(t, 404)
	e.client().do("GET", base+"/data/keys", nil).want(t, 401)
	e.client().do("GET", "/api/monitoring/overview", nil).want(t, 401)
	// Input validation.
	u.do("POST", base+"/migrate", map[string]any{"source_uri": "http://example.com"}).want(t, 400)
	u.do("POST", base+"/migrate", map[string]any{"source_uri": "redis://example.com", "batch_size": 99999}).want(t, 400)
	u.do("POST", base+"/migrate", map[string]any{"source_uri": "redis://example.com", "prefix": "a*b"}).want(t, 400)
	u.do("GET", base+"/data/keys?cursor=abc", nil).want(t, 400)
	u.do("GET", base+"/data/keys?prefix=*", nil).want(t, 400)
	u.do("PUT", base+"/data/key", map[string]any{"key": "", "value": "x"}).want(t, 400)
	u.do("DELETE", base+"/data/key?key=", nil).want(t, 400)
	// SSRF: loopback and private sources are refused, and the password in the
	// URI never comes back in the error.
	for _, src := range []string{"redis://:s3cret@127.0.0.1:6379", "redis://10.1.2.3:6379", "redis://169.254.169.254:6379", "redis://localhost:6379"} {
		r := u.do("POST", base+"/migrate", map[string]any{"source_uri": src}).want(t, 400)
		if strings.Contains(r.raw, "s3cret") || !strings.Contains(r.raw, "public") {
			t.Fatalf("%s: %s", src, r.raw)
		}
	}
	// Monitoring is scoped to the caller.
	ov := u.do("GET", "/api/monitoring/overview", nil).want(t, 200)
	if n := len(ov.m["instances"].([]any)); n != 1 {
		t.Fatalf("instances %d", n)
	}
	if n := len(other.do("GET", "/api/monitoring/overview", nil).want(t, 200).m["instances"].([]any)); n != 0 {
		t.Fatalf("other sees %d instances", n)
	}
	g := u.do("GET", "/api/monitoring/grafana-dashboard", nil).want(t, 200)
	if !strings.Contains(g.h.Get("Content-Disposition"), "attachment") || !strings.Contains(g.raw, "dp-guard") || len(g.m["panels"].([]any)) < 5 {
		t.Fatalf("grafana: %s", g.raw)
	}
}

// TestDataPlaneLive runs against a real Valkey or Redis server when
// CMO_TEST_ADDR (managed instance) and CMO_TEST_SOURCE_ADDR (migration
// source) are set.
func TestDataPlaneLive(t *testing.T) {
	addr, srcAddr := os.Getenv("CMO_TEST_ADDR"), os.Getenv("CMO_TEST_SOURCE_ADDR")
	if addr == "" || srcAddr == "" {
		t.Skip("set CMO_TEST_ADDR and CMO_TEST_SOURCE_ADDR to run against real servers")
	}
	host, port, _ := net.SplitHostPort(addr)
	p, _ := strconv.Atoi(port)
	e := newEnv(t, func(c *config.Config) {
		c.InstanceHost, c.InstancePort, c.InstanceTLS, c.MigrateAllowPrivate = host, p, false, true
	})
	u := e.user("live@example.com")
	id := u.do("POST", "/api/instances", map[string]any{"name": "dp-live"}).want(t, 201).m["id"].(string)
	base := "/api/instances/" + id
	c := u.do("POST", base+"/compat", nil).want(t, 200)
	if c.m["passed"].(float64) < 3 {
		t.Fatalf("compat: %s", c.raw)
	}
	u.do("PUT", base+"/data/key", map[string]any{"key": "dptest:a", "value": "hello", "ttl_seconds": 600}).want(t, 200)
	ks := u.do("GET", base+"/data/keys?prefix=dptest:", nil).want(t, 200)
	if !strings.Contains(ks.raw, "dptest:a") {
		t.Fatalf("keys: %s", ks.raw)
	}
	v := u.do("GET", base+"/data/key?key=dptest:a", nil).want(t, 200)
	if v.m["value"] != "hello" || v.m["ttl_ms"].(float64) <= 0 {
		t.Fatalf("value: %s", v.raw)
	}
	u.do("DELETE", base+"/data/key?key=dptest:a", nil).want(t, 204)
	u.do("GET", base+"/data/key?key=dptest:a", nil).want(t, 404)
	src := "redis://" + srcAddr
	d := u.do("POST", base+"/migrate", map[string]any{"source_uri": src, "prefix": "mig:", "dry_run": true}).want(t, 200)
	if d.m["dry_run"] != true || d.m["migrated"].(float64) != 0 {
		t.Fatalf("dry run: %s", d.raw)
	}
	m := u.do("POST", base+"/migrate", map[string]any{"source_uri": src, "prefix": "mig:", "replace": true}).want(t, 200)
	if m.m["scanned"].(float64) < 1 || m.m["migrated"].(float64) < 1 {
		t.Fatalf("migrate: %s", m.raw)
	}
	ov := u.do("GET", "/api/monitoring/overview?instance="+id, nil, "X-Instance-User", "default").want(t, 200)
	row := ov.m["instances"].([]any)[0].(map[string]any)
	if row["reachable"] != true || row["info"] == nil {
		t.Fatalf("overview: %s", ov.raw)
	}
}
