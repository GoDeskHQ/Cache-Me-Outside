package api

import (
	"html"
	"net/http"
	"strings"
)

// robots.txt and sitemap.xml for crawlers. Admin and app pages are
// disallowed; only public pages are listed in the sitemap.
func (s *Server) crawlFile(w http.ResponseWriter, r *http.Request, which string) {
	base := strings.TrimRight(s.Cfg.PublicURL, "/")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	if which == "/robots.txt" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		body := "User-agent: *\nDisallow: /admin\nDisallow: /app\nDisallow: /api/\n"
		if base != "" {
			body += "Sitemap: " + base + "/sitemap.xml\n"
		}
		_, _ = w.Write([]byte(body))
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<urlset xmlns=\"http://www.sitemaps.org/schemas/sitemap/0.9\">\n")
	for _, p := range []string{"/", "/pricing", "/contact", "/privacy", "/terms", "/security"} {
		b.WriteString("  <url><loc>" + html.EscapeString(base+p) + "</loc></url>\n")
	}
	b.WriteString("</urlset>\n")
	_, _ = w.Write([]byte(b.String()))
}

// adminPageAllowed reports whether the request carries an admin session, and
// whether it is signed in at all.
func (s *Server) adminPageAllowed(r *http.Request) (ok bool, signedIn bool) {
	p, _, err := s.resolve(r)
	if err != nil || p == nil || p.User == nil || p.User.Disabled {
		return false, false
	}
	return IsAdmin(p.User), true
}

// policyDoc returns the policy text as HTML for the policy pages.
func (s *Server) policyDoc(p string) (string, bool) {
	var d legalDoc
	switch p {
	case "/privacy":
		d = s.privacyDoc()
	case "/terms":
		d = s.termsDoc()
	case "/security":
		d = legalDoc{Title: "Security", Updated: legalUpdated, Sections: []section{
			{"Accounts", "Passwords are hashed with Argon2id. Browser sessions use HTTP-only cookies with CSRF protection, and API tokens for the CLI and desktop app are stored only as hashes. Email two-factor sign-in is available in Account settings."},
			{"Payments", "Card details go straight to our payment processor's hosted checkout or fields. They never touch our servers."},
			{"Your data", "Each instance gets its own ACL users and scoped keys, and can be encrypted at rest. Deleting an instance destroys its encryption key."},
			{"Reporting a vulnerability", "See /.well-known/security.txt for the contact address. Please give us a reasonable time to fix an issue before you disclose it."},
		}}
	default:
		return "", false
	}
	var b strings.Builder
	b.WriteString("<article class=\"page narrow prose\"><h1>" + html.EscapeString(d.Title) + "</h1>")
	b.WriteString("<p>Last updated: " + html.EscapeString(d.Updated) + "</p>")
	for _, sec := range d.Sections {
		b.WriteString("<h2>" + html.EscapeString(sec.Heading) + "</h2><p>" + html.EscapeString(sec.Body) + "</p>")
	}
	b.WriteString("</article>")
	return b.String(), true
}
