package api

import (
	"strings"
	"testing"
)

func TestMyActivityIsScopedToTheUser(t *testing.T) {
	e := newEnv(t, nil)
	a := e.user("alice@cache.example")
	b := e.user("bob@cache.example")
	a.do("POST", "/api/instances", map[string]any{"name": "alice-cache"}).want(t, 201)
	b.do("POST", "/api/instances", map[string]any{"name": "bob-cache"}).want(t, 201)

	e.client().do("GET", "/api/account/activity", nil).want(t, 401)
	ra := a.do("GET", "/api/account/activity", nil).want(t, 200)
	seen := map[string]bool{}
	for _, raw := range ra.m["entries"].([]any) {
		en := raw.(map[string]any)
		seen[en["action"].(string)] = true
		for _, k := range []string{"ip", "detail", "actor_email", "actor_id"} {
			if _, ok := en[k]; ok {
				t.Fatalf("activity leaks field %s", k)
			}
		}
	}
	if !seen["instance.create"] || !seen["auth.login"] {
		t.Fatalf("alice is missing her own events: %v", seen)
	}
	if strings.Contains(ra.raw, "bob") {
		t.Fatalf("alice sees bob's activity: %s", ra.raw)
	}
	// Query parameters cannot widen the scope.
	wide := a.do("GET", "/api/account/activity?actor=bob@cache.example&limit=500", nil).want(t, 200)
	if strings.Contains(wide.raw, "bob") {
		t.Fatalf("actor parameter widened the scope: %s", wide.raw)
	}
	only := a.do("GET", "/api/account/activity?action=instance.", nil).want(t, 200)
	for _, raw := range only.m["entries"].([]any) {
		if !strings.HasPrefix(raw.(map[string]any)["action"].(string), "instance.") {
			t.Fatalf("prefix filter leaked: %v", raw)
		}
	}
}

func TestPasswordReset(t *testing.T) {
	e := newEnv(t, nil)
	u := e.user("reset@cache.example")
	other := e.client()

	// Unknown and known emails get the same answer.
	other.do("POST", "/api/auth/password/forgot", map[string]any{"email": "nobody@cache.example"}).want(t, 200)
	other.do("POST", "/api/auth/password/forgot", map[string]any{"email": "reset@cache.example"}).want(t, 200)
	code := e.lastCode("reset@cache.example")

	other.do("POST", "/api/auth/password/reset", map[string]any{"email": "reset@cache.example", "code": "000000", "password": "A brand new passphrase 123"}).want(t, 400)
	other.do("POST", "/api/auth/password/reset", map[string]any{"email": "reset@cache.example", "code": code, "password": "short"}).want(t, 400)
	other.do("POST", "/api/auth/password/reset", map[string]any{"email": "reset@cache.example", "code": code, "password": "A brand new passphrase 123"}).want(t, 200)
	// A code works once.
	other.do("POST", "/api/auth/password/reset", map[string]any{"email": "reset@cache.example", "code": code, "password": "Another new passphrase 456"}).want(t, 400)

	other.do("POST", "/api/auth/login", map[string]any{"email": "reset@cache.example", "password": "A brand new passphrase 123"}).want(t, 200)
	e.client().do("POST", "/api/auth/login", map[string]any{"email": "reset@cache.example", "password": pw}).want(t, 401)
	// The earlier session was ended everywhere.
	u.do("GET", "/api/account", nil).want(t, 401)
}
