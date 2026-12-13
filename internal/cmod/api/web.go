package api

import (
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// WebCSP is the policy for the single-page app. Payment scripts load only
// from Stripe and NMI (Collect.js); there are no inline scripts.
const WebCSP = "default-src 'self'; script-src 'self' https://js.stripe.com https://secure.nmi.com; " +
	"style-src 'self' 'unsafe-inline'; img-src 'self' data: https://*.stripe.com; font-src 'self'; " +
	"connect-src 'self' https://api.stripe.com https://secure.nmi.com; " +
	"frame-src https://js.stripe.com https://hooks.stripe.com https://checkout.stripe.com https://secure.nmi.com; " +
	"frame-ancestors 'none'; base-uri 'none'; form-action 'self' https://checkout.stripe.com; object-src 'none'"

// spaExact lists client routes that answer 200; any other path gets the app
// shell with a 404 status, so the app shows its 404 page and crawlers see a
// real miss.
var spaExact = map[string]bool{
	"/": true, "/pricing": true, "/contact": true, "/privacy": true, "/terms": true, "/security": true,
	"/login": true, "/register": true, "/verify": true, "/forgot": true,
	"/app": true, "/app/billing": true, "/app/account": true, "/app/memory": true, "/app/monitoring": true, "/app/activity": true,
	"/admin": true, "/admin/ops": true, "/admin/heatmap": true, "/admin/crm": true, "/admin/coupons": true, "/admin/audit": true,
}

func isSPARoute(p string) bool {
	if p != "/" {
		p = strings.TrimRight(p, "/")
	}
	if spaExact[p] {
		return true
	}
	if id, ok := strings.CutPrefix(p, "/app/instances/"); ok && len(id) == 32 && strings.Trim(id, "0123456789abcdef") == "" {
		return true
	}
	return false
}

// web serves the built app from WebDir. /api/* and /.well-known/* never fall
// through to HTML: unknown paths there are JSON 404s.
func (s *Server) web(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if strings.HasPrefix(p, "/api/") || p == "/api" || strings.HasPrefix(p, "/.well-known/") || s.WebDir == "" {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Security-Policy", WebCSP)
	clean := path.Clean("/" + p)
	if clean != "/" && !strings.HasSuffix(clean, "/index.html") {
		f := filepath.Join(s.WebDir, filepath.FromSlash(clean))
		if st, err := os.Stat(f); err == nil && st.Mode().IsRegular() {
			if strings.HasPrefix(clean, "/assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "public, max-age=3600")
			}
			if strings.HasSuffix(clean, ".webmanifest") {
				w.Header().Set("Content-Type", "application/manifest+json")
			}
			http.ServeFile(w, r, f)
			return
		}
		if path.Ext(clean) != "" { // a missing asset is a plain 404, not the shell
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
	}
	index, err := os.ReadFile(filepath.Join(s.WebDir, "index.html"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	status := http.StatusOK
	if !isSPARoute(clean) {
		status = http.StatusNotFound
		w.Header().Set("X-Robots-Tag", "noindex")
	}
	w.WriteHeader(status)
	if r.Method == http.MethodGet {
		_, _ = w.Write(index)
	}
}
