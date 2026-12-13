package api

import (
	"context"
	"strings"
	"testing"
)

func TestGodModeCannotActivateSamePlanTwice(t *testing.T) {
	e := newEnv(t, nil)
	u := e.user("twice@cache.example")
	first := u.do("POST", "/api/billing/checkout", map[string]any{"plan": "pro", "coupon": "GodMode"}).want(t, 200)
	if first.m["payment_required"] != false {
		t.Fatalf("first activation: %s", first.raw)
	}
	before, err := e.db.Coupon(context.Background(), "GodMode")
	if err != nil {
		t.Fatal(err)
	}
	second := u.do("POST", "/api/billing/checkout", map[string]any{"plan": "pro", "coupon": "GodMode"}).want(t, 409)
	if !strings.Contains(second.raw, "already have an active pro subscription") {
		t.Fatalf("second activation: %s", second.raw)
	}
	u.do("POST", "/api/billing/payment-intent", map[string]any{"plan": "pro"}).want(t, 409)
	after, _ := e.db.Coupon(context.Background(), "GodMode")
	if after.Uses != before.Uses {
		t.Fatalf("a refused activation burned a coupon use: %d -> %d", before.Uses, after.Uses)
	}
	// A different plan is still allowed.
	u.do("POST", "/api/billing/checkout", map[string]any{"plan": "starter", "coupon": "GodMode"}).want(t, 200)
	subs := u.do("GET", "/api/user/subscriptions", nil).want(t, 200)
	active := 0
	for _, raw := range subs.m["subscriptions"].([]any) {
		if s := raw.(map[string]any); s["status"] == "active" && s["plan"] == "pro" {
			active++
		}
	}
	if active != 1 {
		t.Fatalf("want exactly one active pro subscription, got %d: %s", active, subs.raw)
	}
}

func TestInstanceCreateAuditTarget(t *testing.T) {
	e := newEnv(t, nil)
	u := e.user("target@cache.example")
	id := u.do("POST", "/api/instances", map[string]any{"name": "targeted"}).want(t, 201).m["id"].(string)
	admin := e.user("admin@cachemeoutside.io")
	a := admin.do("GET", "/api/admin/audit?action=instance.create", nil).want(t, 200)
	for _, raw := range a.m["entries"].([]any) {
		if en := raw.(map[string]any); en["target"] == "id="+id {
			return
		}
	}
	t.Fatalf("instance.create row has no target id=%s: %s", id, a.raw)
}
