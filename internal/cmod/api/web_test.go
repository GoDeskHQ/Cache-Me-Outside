package api

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeDist(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	must := func(p, body string) {
		f := filepath.Join(d, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	must("index.html", "<!doctype html><div id=\"root\"></div><script type=\"module\" src=\"/assets/index-abc.js\"></script>")
	must("assets/index-abc.js", "console.log(1)")
	must("favicon.svg", "<svg xmlns=\"http://www.w3.org/2000/svg\"/>")
	must("site.webmanifest", "{}")
	return d
}

func get(t *testing.T, e *env, path string) (int, http.Header, string) {
	t.Helper()
	r, err := http.Get(e.srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return r.StatusCode, r.Header, string(b)
}

func TestServesBuiltWebApp(t *testing.T) {
	e := newEnv(t, nil)
	e.s.WebDir = writeDist(t)
	for _, p := range []string{"/", "/login", "/pricing", "/terms", "/privacy", "/app", "/admin/crm", "/app/instances/0123456789abcdef0123456789abcdef"} {
		code, h, body := get(t, e, p)
		if code != 200 || !strings.Contains(body, "id=\"root\"") || h.Get("Cache-Control") != "no-cache" || !strings.Contains(h.Get("Content-Security-Policy"), "script-src 'self' https://js.stripe.com") {
			t.Fatalf("%s: %d %v", p, code, h)
		}
	}
	code, h, body := get(t, e, "/no-such-page")
	if code != 404 || !strings.Contains(body, "id=\"root\"") || h.Get("X-Robots-Tag") != "noindex" {
		t.Fatalf("unknown route should get the shell with 404: %d", code)
	}
	if code, _, _ := get(t, e, "/404"); code != 404 {
		t.Fatal("/404 should be a real 404")
	}
	code, h, _ = get(t, e, "/assets/index-abc.js")
	if code != 200 || !strings.Contains(h.Get("Cache-Control"), "immutable") || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("asset: %d %v", code, h)
	}
	if _, h, _ := get(t, e, "/site.webmanifest"); h.Get("Content-Type") != "application/manifest+json" {
		t.Fatal("manifest type")
	}
	if code, _, body := get(t, e, "/assets/missing.js"); code != 404 || strings.Contains(body, "root") {
		t.Fatal("missing asset must not return the shell")
	}
	for _, p := range []string{"/api/nope", "/api", "/.well-known/nope"} {
		code, h, body := get(t, e, p)
		if code != 404 || !strings.HasPrefix(h.Get("Content-Type"), "application/json") || strings.Contains(body, "root") {
			t.Fatalf("%s must stay JSON 404: %d %s", p, code, body)
		}
	}
	code, h, body = get(t, e, "/api/health")
	if code != 200 || strings.TrimSpace(body) != `{"status":"ok"}` || !strings.Contains(h.Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatalf("health: %d %s", code, body)
	}
	if code, _, _ := get(t, e, "/.well-known/security.txt"); code != 200 {
		t.Fatal("security.txt")
	}
	if code, _, _ := get(t, e, "/../../etc/passwd"); code != 404 {
		t.Fatal("path traversal")
	}
}

func TestNoWebDirServesAPIOnly(t *testing.T) {
	e := newEnv(t, nil)
	if code, h, _ := get(t, e, "/"); code != 404 || !strings.HasPrefix(h.Get("Content-Type"), "application/json") {
		t.Fatal("without a web dir / is a JSON 404")
	}
}

func TestSessionResumeAndCouponPreview(t *testing.T) {
	e := newEnv(t, nil)
	u := e.user("resume@cache.example")
	csrf := u.csrf
	u.csrf = ""
	me := u.do("GET", "/api/account", nil).want(t, 200)
	if me.m["csrf_token"] != csrf {
		t.Fatal("session CSRF token not returned for resume")
	}
	u.csrf = csrf
	p := u.do("POST", "/api/billing/coupon/preview", map[string]any{"code": "godmode"}).want(t, 200)
	if p.m["valid"] != true || p.m["skips_payment"] != true || p.m["percent_off"] != float64(100) {
		t.Fatalf("preview: %s", p.raw)
	}
	if u.do("POST", "/api/billing/coupon/preview", map[string]any{"code": "nope"}).want(t, 200).m["valid"] != false {
		t.Fatal("invalid coupon previewed as valid")
	}
	c, _ := e.db.Coupon(t.Context(), "GodMode")
	if c.Uses != 0 {
		t.Fatal("preview must not redeem")
	}
	e.client().do("POST", "/api/billing/coupon/preview", map[string]any{"code": "godmode"}).want(t, 401)
	b := e.client()
	b.bearer = u.do("POST", "/api/account/tokens", map[string]any{"name": "cli"}).want(t, 201).m["token"].(string)
	if _, ok := b.do("GET", "/api/account", nil).want(t, 200).m["csrf_token"]; ok {
		t.Fatal("bearer clients get no CSRF token")
	}
}
