package api

import (
	"strings"
	"testing"
)

func TestAuditLogAndMetrics(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.user("admin@cachemeoutside.io")
	u := e.user("audit@cache.example")
	bad := e.client()
	bad.do("POST", "/api/auth/login", map[string]any{"email": "audit@cache.example", "password": "wrong-password-123"}).want(t, 401)

	inst := u.do("POST", "/api/instances", map[string]any{"name": "audited"}).want(t, 201)
	id, _ := inst.m["id"].(string)
	u.do("DELETE", "/api/instances/"+id+"?confirm=audited", nil).want(t, 204)
	admin.do("POST", "/api/admin/coupons", map[string]any{"code": "AUDIT10", "percent_off": 10}).want(t, 201)

	// Users cannot read the log; admins can, filtered by action prefix.
	u.do("GET", "/api/admin/audit", nil).want(t, 403)
	all := admin.do("GET", "/api/admin/audit?limit=200", nil).want(t, 200)
	seen := map[string]int{}
	for _, raw := range all.m["entries"].([]any) {
		en := raw.(map[string]any)
		seen[en["action"].(string)+":"+en["result"].(string)]++
	}
	for _, want := range []string{"auth.login:ok", "auth.login:failed", "instance.create:ok", "instance.delete:ok", "admin.coupon_create:ok"} {
		if seen[want] == 0 {
			t.Fatalf("missing audit %s in %v", want, seen)
		}
	}
	auth := admin.do("GET", "/api/admin/audit?action=auth.", nil).want(t, 200)
	for _, raw := range auth.m["entries"].([]any) {
		if a := raw.(map[string]any)["action"].(string); !strings.HasPrefix(a, "auth.") {
			t.Fatalf("prefix filter leaked %s", a)
		}
	}
	del := admin.do("GET", "/api/admin/audit?action=instance.delete", nil).want(t, 200)
	en := del.m["entries"].([]any)[0].(map[string]any)
	if en["actor_email"] != "audit@cache.example" || !strings.Contains(en["target"].(string), id) {
		t.Fatalf("delete entry: %v", en)
	}
	if strings.Contains(all.raw, "wrong-password-123") || strings.Contains(all.raw, "password_hash") {
		t.Fatal("audit log leaks a secret")
	}

	// Metrics: never public, open to admins and the node token.
	e.client().do("GET", "/api/admin/metrics", nil).want(t, 401)
	u.do("GET", "/api/admin/metrics", nil).want(t, 403)
	n := e.client()
	n.bearer = "wrong"
	n.do("GET", "/api/admin/metrics", nil).want(t, 401)
	n.bearer = "node-secret"
	m := n.do("GET", "/api/admin/metrics", nil).want(t, 200)
	for _, want := range []string{"# TYPE cmo_http_requests_total counter", "cmo_users 2", "cmo_audit_log_entries", "route=\"/api/instances\"", "cmo_audit_events_total{action=\"instance.delete\"} 1"} {
		if !strings.Contains(m.raw, want) {
			t.Fatalf("metrics missing %q:\n%s", want, m.raw)
		}
	}
	if !strings.HasPrefix(m.h.Get("Content-Type"), "text/plain") {
		t.Fatal(m.h.Get("Content-Type"))
	}
	admin.do("GET", "/api/admin/metrics", nil).want(t, 200)
}
