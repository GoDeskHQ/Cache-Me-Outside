package api

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every route the React router knows must load directly (refresh, bookmark)
// with HTTP 200; unknown paths keep the 404 status.
func TestEverySPARouteLoadsDirectly(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "web", "src", "router.tsx"))
	if err != nil {
		t.Fatal(err)
	}
	app, err := os.ReadFile(filepath.Join("..", "..", "..", "web", "src", "App.tsx"))
	if err != nil {
		t.Fatal(err)
	}
	routes := map[string]bool{}
	for _, m := range regexp.MustCompile(`"(/(?:app|admin|pricing|contact|privacy|terms|security|login|register|verify)[a-z0-9/-]*)"`).FindAllStringSubmatch(string(src)+string(app), -1) {
		if !strings.HasPrefix(m[1], "/app/instance") && !strings.HasPrefix(m[1], "/api") {
			routes[m[1]] = true
		}
	}
	routes["/"] = true
	routes["/app/instances/"+strings.Repeat("a", 32)] = true
	for _, must := range []string{"/admin/audit", "/app/memory", "/app/monitoring", "/app/billing", "/admin/ops"} {
		if !routes[must] {
			t.Fatalf("route %s not found in the router source; the extraction is broken", must)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html><div id=\"root\"></div>"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, nil)
	e.s.WebDir = dir
	c := e.client()
	c.hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	admin := e.user("admin@cachemeoutside.co")
	for r := range routes {
		who := c
		if strings.HasPrefix(r, "/admin") {
			who = admin // admin pages are served only to a signed-in admin
		}
		if got := who.do("GET", r, nil).code; got != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", r, got)
		}
		if !isSPARoute(r) {
			t.Errorf("%s is not in the SPA allowlist", r)
		}
	}
	for _, miss := range []string{"/does-not-exist", "/app/nope", "/admin/secret", "/app/instances/xyz"} {
		want := http.StatusNotFound
		if strings.HasPrefix(miss, "/admin") {
			want = http.StatusSeeOther // unknown admin paths send anonymous visitors to sign in
		}
		if got := c.do("GET", miss, nil).code; got != want {
			t.Errorf("GET %s = %d, want %d", miss, got, want)
		}
	}
}

func TestSessionEndpoint(t *testing.T) {
	e := newEnv(t, nil)
	anon := e.client().do("GET", "/api/session", nil).want(t, 200)
	if anon.m["authenticated"] != false || anon.m["user"] != nil {
		t.Fatalf("anonymous session: %s", anon.raw)
	}
	e.client().do("GET", "/api/account", nil).want(t, 401)
	u := e.user("session@cache.example")
	me := u.do("GET", "/api/session", nil).want(t, 200)
	if me.m["authenticated"] != true || me.m["user"].(map[string]any)["email"] != "session@cache.example" || me.m["csrf_token"] == "" {
		t.Fatalf("signed-in session: %s", me.raw)
	}
}
