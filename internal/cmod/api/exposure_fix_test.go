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

func TestSEOHeadLlmsTrustAndNoIndex(t *testing.T) {
	dir := t.TempDir()
	fullIndex := `<!doctype html><html lang="en"><head><title>Old</title><meta name="description" content="Old"></head><body><div id="root" data-shell="cmo"></div></body></html>`
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(fullIndex), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "og-1200x630-dark.png"), []byte("pngdata"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(c *config.Config) { c.PublicURL = "https://cachemeoutside.co" })
	e.s.WebDir = dir
	c := e.client()

	// Home page: absolute og:image, full OG/Twitter/canonical, JSON-LD, hero shell without <article>.
	home := c.do("GET", "/", nil).want(t, 200)
	for _, want := range []string{
		`<link rel="canonical" href="https://cachemeoutside.co/">`,
		`<meta property="og:image" content="https://cachemeoutside.co/og-1200x630-dark.png">`,
		`<meta property="og:description"`,
		`<meta property="og:url" content="https://cachemeoutside.co/">`,
		`<meta property="og:site_name" content="Cache Me Outside">`,
		`<meta property="og:type" content="website">`,
		`<meta name="twitter:image" content="https://cachemeoutside.co/og-1200x630-dark.png">`,
		`"SoftwareApplication"`,
		`"Organization"`,
		`The cache that stays on your desk.`,
	} {
		if !strings.Contains(home.raw, want) {
			t.Errorf("GET / missing %q", want)
		}
	}
	if strings.Contains(home.raw, "<article") {
		t.Error("GET / should not contain <article")
	}

	// /about and /trust: 200, server-rendered prose, unique canonical + title.
	for p, want := range map[string][]string{
		"/about": {"About Cache Me Outside", "Built by GoDesk", `href="https://cachemeoutside.co/about"`},
		"/trust": {"Trust &amp; Compliance", "Encryption and key custody", `href="https://cachemeoutside.co/trust"`},
	} {
		r := c.do("GET", p, nil).want(t, 200)
		for _, w := range want {
			if !strings.Contains(r.raw, w) {
				t.Errorf("GET %s missing %q", p, w)
			}
		}
	}

	// /llms.txt
	llms := c.do("GET", "/llms.txt", nil).want(t, 200)
	for _, w := range []string{"# Cache Me Outside", "GoDesk", "https://cachemeoutside.co/about", "https://cachemeoutside.co/trust"} {
		if !strings.Contains(llms.raw, w) {
			t.Errorf("/llms.txt missing %q", w)
		}
	}
	if strings.Contains(strings.ToLower(llms.raw), "redis") || strings.Contains(strings.ToLower(llms.raw), "valkey") {
		t.Errorf("/llms.txt leaked external brand name: %s", llms.raw)
	}

	// /robots.txt AI-training crawler block + /sitemap.xml includes /about & /trust.
	rob := c.do("GET", "/robots.txt", nil).want(t, 200)
	for _, bot := range []string{"User-agent: GPTBot", "User-agent: ClaudeBot", "User-agent: CCBot", "Disallow: /login"} {
		if !strings.Contains(rob.raw, bot) {
			t.Errorf("/robots.txt missing %q", bot)
		}
	}
	sm := c.do("GET", "/sitemap.xml", nil).want(t, 200)
	for _, loc := range []string{"https://cachemeoutside.co/about", "https://cachemeoutside.co/trust"} {
		if !strings.Contains(sm.raw, loc) {
			t.Errorf("/sitemap.xml missing %q", loc)
		}
	}

	// /og.png alias
	c.do("GET", "/og.png", nil).want(t, 200)

	// Auth and console routes carry noindex, nofollow.
	for _, p := range []string{"/login", "/register", "/verify", "/forgot", "/app", "/app/monitoring"} {
		r := c.do("GET", p, nil).want(t, 200)
		if r.h.Get("X-Robots-Tag") != "noindex, nofollow" {
			t.Errorf("GET %s X-Robots-Tag = %q, want noindex, nofollow", p, r.h.Get("X-Robots-Tag"))
		}
		if !strings.Contains(r.raw, `<meta name="robots" content="noindex, nofollow">`) {
			t.Errorf("GET %s missing robots meta noindex, nofollow", p)
		}
	}
}
