package api

import (
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/config"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdminPagesNeedAdminSession(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(`<!doctype html><div id="root" data-shell="cmo"></div>`), 0o644); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, nil)
	e.s.WebDir = dir
	anon := e.client()
	anon.hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for _, p := range []string{"/admin", "/admin/ops", "/admin/audit"} {
		r := anon.do("GET", p, nil)
		if r.code != http.StatusSeeOther || !strings.HasPrefix(r.h.Get("Location"), "/login?next=") {
			t.Errorf("anonymous GET %s = %d %q dbg=%q ct=%q, want 303 to /login: %s", p, r.code, r.h.Get("Location"), r.h.Get("X-Dbg"), r.h.Get("Content-Type"), r.raw)
		}
	}
	user := e.user("someone@example.com")
	if got := user.do("GET", "/admin", nil).code; got != http.StatusForbidden {
		t.Errorf("regular user GET /admin = %d, want 403", got)
	}
	admin := e.user("admin@cachemeoutside.co")
	if got := admin.do("GET", "/admin", nil).code; got != http.StatusOK {
		t.Errorf("admin GET /admin = %d, want 200", got)
	}
	// The admin API stays closed to anonymous callers.
	anon.do("GET", "/api/admin/users", nil).want(t, http.StatusUnauthorized)
}

func TestPolicyPagesCarryTheirText(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(`<!doctype html><div id="root" data-shell="cmo"></div>`), 0o644); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, nil)
	e.s.WebDir = dir
	c := e.client()
	for p, want := range map[string][]string{
		"/privacy":  {"Privacy Policy", "What we collect", "Last updated"},
		"/terms":    {"Terms of Service", "SMS messaging terms", "Reply STOP"},
		"/security": {"Security", "Reporting a vulnerability", "security.txt"},
	} {
		r := c.do("GET", p, nil).want(t, 200)
		for _, w := range want {
			if !strings.Contains(r.raw, w) {
				t.Errorf("GET %s does not contain %q", p, w)
			}
		}
	}
	if r := c.do("GET", "/", nil).want(t, 200); strings.Contains(r.raw, "<article") {
		t.Error("home page should not carry policy text")
	}
}

func TestRobotsAndSitemap(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(`<!doctype html><div id="root" data-shell="cmo"></div>`), 0o644); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(c *config.Config) { c.PublicURL = "https://cache.example" })
	e.s.WebDir = dir
	c := e.client()
	r := c.do("GET", "/robots.txt", nil).want(t, 200)
	for _, w := range []string{"Disallow: /admin", "Disallow: /app", "Sitemap: https://cache.example/sitemap.xml"} {
		if !strings.Contains(r.raw, w) {
			t.Errorf("robots.txt missing %q: %s", w, r.raw)
		}
	}
	m := c.do("GET", "/sitemap.xml", nil).want(t, 200)
	if !strings.Contains(m.raw, "<loc>https://cache.example/privacy</loc>") || strings.Contains(m.raw, "/admin") || strings.Contains(m.raw, "/app") {
		t.Errorf("sitemap.xml: %s", m.raw)
	}
}
