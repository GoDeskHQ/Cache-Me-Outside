package api

import (
	"strings"
	"testing"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/config"
)

func TestConnectInfo(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.InstanceHost = "{name}.db.cache.example"; c.InstancePort = 6380 })
	u := e.user("connect@cache.example")
	other := e.user("other@cache.example")
	id := u.do("POST", "/api/instances", map[string]any{"name": "shop"}).want(t, 201).m["id"].(string)
	other.do("GET", "/api/instances/"+id+"/connect", nil).want(t, 404)
	e.client().do("GET", "/api/instances/"+id+"/connect", nil).want(t, 401)

	r := u.do("GET", "/api/instances/"+id+"/connect", nil).want(t, 200)
	if got := r.m["connection_string"]; got != "rediss://default:<password>@shop.db.cache.example:6380" {
		t.Fatalf("connection string: %v", got)
	}
	if n := len(r.m["snippets"].([]any)); n != 7 {
		t.Fatalf("want 7 snippets, got %d", n)
	}
	if strings.Contains(r.raw, "password\":\"") {
		t.Fatalf("connect info must not carry a password: %s", r.raw)
	}
	one := u.do("GET", "/api/instances/"+id+"/connect?client=redis-py&user=app", nil).want(t, 200)
	sn := one.m["snippets"].([]any)
	if len(sn) != 1 || !strings.Contains(sn[0].(map[string]any)["code"].(string), "ssl=True") {
		t.Fatalf("redis-py snippet: %s", one.raw)
	}
	u.do("GET", "/api/instances/"+id+"/connect?client=nope", nil).want(t, 400)
	u.do("GET", "/api/instances/"+id+"/connect?user=bad%20name", nil).want(t, 400)
}

func TestSnapshots(t *testing.T) {
	e := newEnv(t, nil)
	u := e.user("snap@cache.example")
	other := e.user("snap-other@cache.example")
	id := u.do("POST", "/api/instances", map[string]any{"name": "snappy"}).want(t, 201).m["id"].(string)
	other.do("POST", "/api/instances/"+id+"/snapshots", nil).want(t, 404)
	s := u.do("POST", "/api/instances/"+id+"/snapshots", nil).want(t, 202)
	sid := s.m["id"].(string)
	if s.m["status"] != "requested" {
		t.Fatalf("snapshot: %s", s.raw)
	}
	u.do("POST", "/api/instances/"+id+"/snapshots", nil).want(t, 409) // one open request at a time

	n := e.client()
	n.bearer = "node-secret"
	d := n.do("GET", "/api/nodes/desired", nil).want(t, 200)
	if ps := d.m["snapshots"].([]any); len(ps) != 1 || ps[0].(map[string]any)["id"] != sid {
		t.Fatalf("pending snapshots: %s", d.raw)
	}
	e.client().do("POST", "/api/nodes/snapshots/"+sid, map[string]any{"node": "node-a", "status": "started"}).want(t, 401)
	n.do("POST", "/api/nodes/snapshots/"+sid, map[string]any{"node": "node-a", "status": "bogus"}).want(t, 409)
	n.do("POST", "/api/nodes/snapshots/"+sid, map[string]any{"node": "node-a", "status": "started"}).want(t, 200)
	n.do("POST", "/api/nodes/snapshots/"+sid, map[string]any{"node": "node-a", "status": "completed", "detail": "rdb ok"}).want(t, 200)
	n.do("POST", "/api/nodes/snapshots/"+sid, map[string]any{"node": "node-a", "status": "failed"}).want(t, 409) // finished is final
	n.do("POST", "/api/nodes/snapshots/missing", map[string]any{"node": "node-a", "status": "started"}).want(t, 404)
	if ps := n.do("GET", "/api/nodes/desired", nil).want(t, 200).m["snapshots"].([]any); len(ps) != 0 {
		t.Fatalf("still pending: %v", ps)
	}
	l := u.do("GET", "/api/instances/"+id+"/snapshots", nil).want(t, 200)
	got := l.m["snapshots"].([]any)[0].(map[string]any)
	if got["status"] != "completed" || got["detail"] != "rdb ok" || got["requested_by"] != nil {
		t.Fatalf("list: %s", l.raw)
	}
	u.do("POST", "/api/instances/"+id+"/snapshots", nil).want(t, 202) // a new request is allowed once finished

	admin := e.user("admin@cachemeoutside.co")
	a := admin.do("GET", "/api/admin/audit?action=instance.snapshot", nil).want(t, 200)
	if len(a.m["entries"].([]any)) < 2 {
		t.Fatalf("snapshot requests must be audited: %s", a.raw)
	}
}

func TestMetricsSummary(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.user("admin@cachemeoutside.co")
	u := e.user("metrics@cache.example")
	u.do("POST", "/api/instances", map[string]any{"name": "counted"}).want(t, 201)
	u.do("GET", "/api/admin/metrics/summary", nil).want(t, 403)
	e.client().do("GET", "/api/admin/metrics/summary", nil).want(t, 401)
	r := admin.do("GET", "/api/admin/metrics/summary", nil).want(t, 200)
	for _, k := range []string{"uptime_seconds", "users", "admins", "instances", "instances_reporting", "audit_log_entries", "requests_total", "server_errors", "top_routes"} {
		if _, ok := r.m[k]; !ok {
			t.Fatalf("summary missing %s: %s", k, r.raw)
		}
	}
	if r.m["users"].(float64) < 2 || r.m["requests_total"].(float64) < 1 {
		t.Fatalf("summary counts: %s", r.raw)
	}
	// The Prometheus text endpoint is unchanged.
	p := admin.do("GET", "/api/admin/metrics", nil).want(t, 200)
	if !strings.Contains(p.raw, "# TYPE") {
		t.Fatalf("prometheus text changed: %.200s", p.raw)
	}
}
