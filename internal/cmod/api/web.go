package api

import (
	"html"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// WebCSP is the policy for the single-page app. Payment scripts load only
// from Stripe and NMI (Collect.js); there are no inline executable scripts.
const WebCSP = "default-src 'self'; script-src 'self' https://js.stripe.com https://secure.nmi.com; " +
	"style-src 'self' 'unsafe-inline'; img-src 'self' data: https://*.stripe.com; font-src 'self'; " +
	"connect-src 'self' https://api.stripe.com https://secure.nmi.com; " +
	"frame-src https://js.stripe.com https://hooks.stripe.com https://checkout.stripe.com https://secure.nmi.com; " +
	"frame-ancestors 'none'; base-uri 'none'; form-action 'self' https://checkout.stripe.com; object-src 'none'"

// spaExact lists client routes that answer 200; any other path gets the app
// shell with a 404 status, so the app shows its 404 page and crawlers see a
// real miss.
var spaExact = map[string]bool{
	"/": true, "/pricing": true, "/about": true, "/trust": true, "/contact": true, "/privacy": true, "/terms": true, "/cookies": true, "/security": true,
	"/login": true, "/register": true, "/verify": true, "/forgot": true,
	"/app": true, "/app/billing": true, "/app/account": true, "/app/memory": true, "/app/monitoring": true, "/app/activity": true,
	"/oauth/authorize": true,
	"/admin":           true, "/admin/ops": true, "/admin/heatmap": true, "/admin/crm": true, "/admin/coupons": true, "/admin/audit": true, "/admin/tokens": true,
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

func isNoIndexRoute(clean string) bool {
	switch clean {
	case "/login", "/register", "/verify", "/forgot", "/app", "/admin", "/oauth/authorize":
		return true
	}
	return strings.HasPrefix(clean, "/app/") || strings.HasPrefix(clean, "/admin/")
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
	if clean == "/robots.txt" || clean == "/sitemap.xml" || clean == "/llms.txt" {
		s.crawlFile(w, r, clean)
		return
	}
	if clean == "/og.png" {
		f := filepath.Join(s.WebDir, "og-1200x630-dark.png")
		if st, err := os.Stat(f); err == nil && st.Mode().IsRegular() {
			w.Header().Set("Cache-Control", "public, max-age=3600")
			http.ServeFile(w, r, f)
			return
		}
	}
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
	// The admin pages' shell is served only to a signed-in admin. Everyone
	// else is sent to sign in (or told they have no access); the admin API
	// is gated separately by s.admin.
	if clean == "/admin" || strings.HasPrefix(clean, "/admin/") {
		if ok, signedIn := s.adminPageAllowed(r); !ok {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Robots-Tag", "noindex, nofollow")
			if !signedIn {
				http.Redirect(w, r, "/login?next="+url.QueryEscape(clean), http.StatusSeeOther)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			http.Error(w, "admin only", http.StatusForbidden)
			return
		}
	}
	index, err := os.ReadFile(filepath.Join(s.WebDir, "index.html"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	is404 := !isSPARoute(clean)
	index = s.injectHead(index, clean, is404)
	// Policy and trust pages carry their text in the HTML itself, and "/"
	// carries the hero shell for fast first contentful paint; the app
	// replaces it seamlessly when it starts.
	if doc, plans, ok := s.prerenderedPage(clean); ok {
		attrs := " data-prerender=\"1\""
		if plans != "" {
			attrs += " data-plans=\"" + html.EscapeString(plans) + "\""
		}
		index = []byte(strings.Replace(string(index), "<div id=\"root\" data-shell=\"cmo\"></div>", "<div id=\"root\" data-shell=\"cmo\""+attrs+">"+doc+"</div>", 1))
	} else if doc, ok := s.policyDoc(clean); ok {
		index = []byte(strings.Replace(string(index), "<div id=\"root\" data-shell=\"cmo\"></div>", "<div id=\"root\" data-shell=\"cmo\">"+doc+"</div>", 1))
	} else if clean == "/" {
		index = []byte(strings.Replace(string(index), "<div id=\"root\" data-shell=\"cmo\"></div>", "<div id=\"root\" data-shell=\"cmo\">"+landingShellHTML()+"</div>", 1))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	status := http.StatusOK
	if is404 {
		status = http.StatusNotFound
		w.Header().Set("X-Robots-Tag", "noindex")
	} else if isNoIndexRoute(clean) {
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	}
	w.WriteHeader(status)
	if r.Method == http.MethodGet {
		_, _ = w.Write(index)
	}
}
