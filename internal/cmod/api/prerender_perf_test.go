package api

import (
	"compress/gzip"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/config"
)

func TestPlanMoneyMatchesWebFormatting(t *testing.T) {
	for cents, want := range map[int64]string{1900: "$19", 12345: "$123.45", 123456789: "$1,234,567.89", 5: "$0.05"} {
		if got := planMoney(cents, "usd"); got != want {
			t.Errorf("planMoney(%d) = %q, want %q", cents, got, want)
		}
	}
}

func TestPrerenderedPagesAreServedAndHydratable(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(`<!doctype html><div id="root" data-shell="cmo"></div>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "prerender"), 0o755); err != nil {
		t.Fatal(err)
	}
	page := `<div class="site"><main id="main"><section class="page"><h1>Pay</h1>` + pricingLoading + `</section></main><footer>© <!-- -->2001<!-- --> Cache Me Outside</footer></div>`
	for _, r := range []string{"pricing", "about"} {
		if err := os.WriteFile(filepath.Join(dir, "prerender", r+".html"), []byte(strings.Replace(page, "Pay", r, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e := newEnv(t, func(c *config.Config) { c.PlanPriceCents["standard"] = 1900 })
	e.s.WebDir = dir
	c := e.client()
	r := c.do("GET", "/pricing", nil).want(t, 200)
	for _, w := range []string{`data-prerender="1"`, `data-plans="`, `<h2 class="plan__name">Standard</h2>`, `$19<small>/month</small>`, `$9<small>/month</small>`, "Cache Me Outside</footer>"} {
		if !strings.Contains(r.raw, w) {
			t.Errorf("/pricing missing %q: %s", w, r.raw)
		}
	}
	if strings.Contains(r.raw, "Loading plans") || strings.Contains(r.raw, "<!-- -->2001<!-- -->") {
		t.Errorf("/pricing kept placeholder content: %s", r.raw)
	}
	a := c.do("GET", "/about", nil).want(t, 200)
	if !strings.Contains(a.raw, `data-prerender="1"`) || strings.Contains(a.raw, "data-plans") {
		t.Errorf("/about prerender markers wrong: %s", a.raw)
	}
	// Without prerendered files the older text shell is still served.
	if p := c.do("GET", "/privacy", nil).want(t, 200); !strings.Contains(p.raw, "Privacy Policy") || strings.Contains(p.raw, "data-prerender") {
		t.Errorf("/privacy fallback wrong: %s", p.raw)
	}
}

func TestStaticResponsesAreGzipped(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(`<!doctype html><div id="root" data-shell="cmo"></div>`+strings.Repeat("<!-- pad -->", 50)), 0o644); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, nil)
	e.s.WebDir = dir
	req, _ := http.NewRequest("GET", e.srv.URL+"/privacy", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	res, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip, got %q", res.Header.Get("Content-Encoding"))
	}
	zr, err := gzip.NewReader(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(zr)
	if !strings.Contains(string(body), "Privacy Policy") {
		t.Errorf("gzip body does not decode to the page: %s", body)
	}
	preq, _ := http.NewRequest("GET", e.srv.URL+"/privacy", nil)
	preq.Header.Set("Accept-Encoding", "identity")
	pres, err := http.DefaultTransport.RoundTrip(preq)
	if err != nil {
		t.Fatal(err)
	}
	pres.Body.Close()
	plain := resp{h: pres.Header}
	if plain.h.Get("Content-Encoding") != "" {
		t.Errorf("client without Accept-Encoding got %q", plain.h.Get("Content-Encoding"))
	}
	api, _ := http.NewRequest("GET", e.srv.URL+"/api/legal/privacy", nil)
	api.Header.Set("Accept-Encoding", "gzip")
	ar, err := http.DefaultTransport.RoundTrip(api)
	if err != nil {
		t.Fatal(err)
	}
	ar.Body.Close()
	if ar.Header.Get("Content-Encoding") != "" {
		t.Errorf("API response should not be gzipped here")
	}
}
