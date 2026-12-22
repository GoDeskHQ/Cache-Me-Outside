package api

import (
	"encoding/json"
	"html"
	"net/http"
	"regexp"
	"strings"
)

const defaultPublicURL = "https://cachemeoutside.co"

var publicSitemapRoutes = []string{"/", "/pricing", "/about", "/trust", "/security", "/privacy", "/terms", "/cookies", "/contact"}

var aiTrainingCrawlers = []string{
	"GPTBot",
	"CCBot",
	"ClaudeBot",
	"anthropic-ai",
	"Google-Extended",
	"Bytespider",
	"Applebot-Extended",
	"Meta-ExternalAgent",
	"Amazonbot",
	"cohere-ai",
	"Diffbot",
}

func (s *Server) publicBase() string {
	base := strings.TrimRight(strings.TrimSpace(s.Cfg.PublicURL), "/")
	if base == "" {
		return defaultPublicURL
	}
	return base
}

// robots.txt, sitemap.xml and llms.txt for crawlers. Admin, app and auth
// pages are disallowed; only public pages are listed in the sitemap.
func (s *Server) crawlFile(w http.ResponseWriter, r *http.Request, which string) {
	base := strings.TrimRight(strings.TrimSpace(s.Cfg.PublicURL), "/")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	switch which {
	case "/robots.txt":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		var b strings.Builder
		b.WriteString("User-agent: *\nDisallow: /admin\nDisallow: /app\nDisallow: /api/\nDisallow: /login\nDisallow: /register\nDisallow: /verify\nDisallow: /forgot\n")
		if base != "" {
			b.WriteString("Sitemap: " + base + "/sitemap.xml\n")
		}
		b.WriteString("\n# Block AI model training crawlers\n")
		for _, bot := range aiTrainingCrawlers {
			b.WriteString("User-agent: " + bot + "\nDisallow: /\n\n")
		}
		_, _ = w.Write([]byte(b.String()))
		return
	case "/llms.txt":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		origin := s.publicBase()
		body := "# Cache Me Outside\n\n" +
			"> Managed RESP-compatible in-memory cache and data store by GoDesk, with per-service ACL users, scoped prefix keys, encryption at rest, Prometheus and Grafana monitoring, headless CLI, and desktop console.\n\n" +
			"Cache Me Outside provides managed and self-hostable cache instances that speak the standard RESP wire protocol so existing clients work without code changes. Every instance supports dedicated ACL users, time-limited scoped keys, live metrics, and optional encryption at rest backed by Encryptoglyph.\n\n" +
			"## Key capabilities\n\n" +
			"- Drop-in RESP wire-protocol compatibility with per-service ACL users and prefix-scoped keys\n" +
			"- Encryption at rest with customer-controlled key references via Encryptoglyph\n" +
			"- Headless cmo CLI, REST API, desktop app, and browser console\n" +
			"- Built-in instance monitoring, slowlog inspection, and Prometheus / Grafana dashboards\n" +
			"- Hypervisor-aware deployment across Proxmox VE, vCenter, Prism, Xen Orchestra, Docker, and Kubernetes\n\n" +
			"## Public pages\n\n" +
			"- [Home](" + origin + "/): Overview of Cache Me Outside managed cache instances\n" +
			"- [Pricing](" + origin + "/pricing): Starter, Standard, and Pro plans\n" +
			"- [About](" + origin + "/about): Who builds Cache Me Outside and how the platform is designed\n" +
			"- [Trust](" + origin + "/trust): Security controls, privacy posture, and compliance overview\n" +
			"- [Security](" + origin + "/security): Account protection, encryption at rest, and vulnerability disclosure\n" +
			"- [Privacy Policy](" + origin + "/privacy): Data collection, zero-cookie analytics, and account choices\n" +
			"- [Terms of Service](" + origin + "/terms): Service terms, billing, and acceptable use\n" +
			"- [Contact](" + origin + "/contact): Reach the GoDesk team\n\n" +
			"## Security contact\n\n" +
			"- Security policy: " + origin + "/.well-known/security.txt\n"
		_, _ = w.Write([]byte(body))
		return
	default:
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		var b strings.Builder
		b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<urlset xmlns=\"http://www.sitemaps.org/schemas/sitemap/0.9\">\n")
		for _, p := range publicSitemapRoutes {
			b.WriteString("  <url><loc>" + html.EscapeString(base+p) + "</loc></url>\n")
		}
		b.WriteString("</urlset>\n")
		_, _ = w.Write([]byte(b.String()))
	}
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

// policyDoc returns the text as HTML for the policy and trust pages so
// crawlers and clients without JavaScript see the real content immediately.
func (s *Server) policyDoc(p string) (string, bool) {
	var d legalDoc
	switch p {
	case "/privacy":
		d = s.privacyDoc()
	case "/terms":
		d = s.termsDoc()
	case "/cookies":
		d = cookiesDoc()
	case "/security":
		d = legalDoc{Title: "Security", Updated: legalUpdated, Sections: []section{
			{"Accounts", "Passwords are hashed with Argon2id. Browser sessions use HTTP-only cookies with CSRF protection, and API tokens for the CLI and desktop app are stored only as hashes. Email two-factor sign-in is available in Account settings."},
			{"Payments", "Card details go straight to our payment processor's hosted checkout or fields. They never touch our servers."},
			{"Your data", "Each instance gets its own ACL users and scoped keys, and can be encrypted at rest. Deleting an instance destroys its encryption key."},
			{"Reporting a vulnerability", "See /.well-known/security.txt for the contact address. Please give us a reasonable time to fix an issue before you disclose it."},
		}}
	case "/about":
		d = legalDoc{Title: "About Cache Me Outside", Updated: "2026-12-21", Sections: []section{
			{"Built by GoDesk", "Cache Me Outside is a managed and self-hostable in-memory cache platform built by GoDesk. It gives engineering teams predictable RESP-compatible caching without surrendering control of their keys, infrastructure, or telemetry."},
			{"Designed for operators and developers", "Every capability in the browser console is available through the headless cmo CLI, the desktop app, and the authenticated REST API. Teams can inspect live metrics, slowlogs, and memory usage directly or connect Prometheus and Grafana."},
			{"Security and isolation first", "Instances use per-service ACL users, prefix-scoped keys with expiration, and optional encryption at rest backed by Encryptoglyph. Destructive actions require explicit confirmation."},
			{"Get in touch", "Questions about plans, self-hosted deployments, or hypervisor integrations can be sent through our contact page at /contact, or to security@godesk.io for security inquiries."},
		}}
	case "/trust":
		d = legalDoc{Title: "Trust & Compliance", Updated: "2026-12-21", Sections: []section{
			{"Encryption and key custody", "All browser and API traffic is protected by TLS with HSTS. Cache instances support encryption at rest with key references managed through Encryptoglyph; deleting an instance destroys its key reference."},
			{"Authentication and access control", "Account passwords are stored using Argon2id. Browser sessions use HTTP-only, SameSite cookies with CSRF tokens, and CLI or desktop API tokens are stored only as one-way hashes. Email two-factor authentication is available for every account."},
			{"Privacy-respecting telemetry", "Public pages use cookieless, IP-free aggregate analytics that respect Do Not Track (DNT) and Global Privacy Control (GPC) headers. No third-party ad trackers are loaded."},
			{"Auditability and operational controls", "Administrative actions, key lifecycle events, and snapshot requests are recorded in an immutable audit log. Payment card handling is delegated to hosted payment processor fields so card data never touches our servers."},
			{"Vulnerability disclosure", "Security researchers can reach us using the contact details published at /.well-known/security.txt."},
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

// landingShellHTML returns lightweight above-the-fold HTML for "/" so mobile
// browsers paint the hero immediately before the JS bundle finishes hydrating.
func landingShellHTML() string {
	return "<div class=\"site\"><main id=\"main\"><section class=\"hero\"><div class=\"hero__copy\">" +
		"<p class=\"eyebrow\">Managed cache · RESP-compatible</p>" +
		"<h1>The cache that stays on your desk.</h1>" +
		"<p class=\"lede\">Spin up a RESP-compatible cache instance in seconds, hand each service its own ACL user and scoped key, and watch memory and hit ratio from one console. Your data is encrypted at rest with keys you control.</p>" +
		"<div class=\"row\"><a href=\"/register\" class=\"btn btn--primary\">Create an instance</a><a href=\"/pricing\" class=\"btn\">See pricing</a></div>" +
		"</div></section></main></div>"
}

type routeMeta struct {
	Title       string
	Description string
	NoIndex     bool
	IsHome      bool
}

func metaForRoute(clean string, is404 bool) routeMeta {
	if is404 {
		return routeMeta{
			Title:       "Page not found · Cache Me Outside",
			Description: "The requested page could not be found on Cache Me Outside.",
			NoIndex:     true,
		}
	}
	switch clean {
	case "/":
		return routeMeta{
			Title:       "Cache Me Outside: managed cache, kept on your desk",
			Description: "Managed RESP-compatible cache instances with ACL users, scoped keys, Prometheus and Grafana metrics, and encryption at rest.",
			IsHome:      true,
		}
	case "/pricing":
		return routeMeta{
			Title:       "Pricing · Cache Me Outside",
			Description: "Simple monthly pricing for Starter, Standard, and Pro managed RESP-compatible cache instances with ACL users and encryption at rest.",
		}
	case "/about":
		return routeMeta{
			Title:       "About · Cache Me Outside",
			Description: "Learn how GoDesk builds Cache Me Outside: managed and self-hostable RESP-compatible caching with headless CLI, desktop app, and strict key isolation.",
		}
	case "/trust":
		return routeMeta{
			Title:       "Trust & Compliance · Cache Me Outside",
			Description: "Security controls, encryption at rest, Argon2id authentication, zero-cookie analytics, and auditability for Cache Me Outside.",
		}
	case "/security":
		return routeMeta{
			Title:       "Security · Cache Me Outside",
			Description: "How Cache Me Outside protects accounts, payments, and instance data, plus vulnerability disclosure details.",
		}
	case "/privacy":
		return routeMeta{
			Title:       "Privacy Policy · Cache Me Outside",
			Description: "What data Cache Me Outside collects, how zero-cookie analytics respect DNT and GPC, and how to manage or delete your account.",
		}
	case "/cookies":
		return routeMeta{
			Title:       "Cookie Policy · Cache Me Outside",
			Description: "How Cache Me Outside uses strictly necessary cookies and why its analytics set no cookies at all.",
		}
	case "/terms":
		return routeMeta{
			Title:       "Terms of Service · Cache Me Outside",
			Description: "Terms of service, acceptable use, billing, and SMS notification terms for Cache Me Outside.",
		}
	case "/contact":
		return routeMeta{
			Title:       "Contact · Cache Me Outside",
			Description: "Contact the GoDesk team about Cache Me Outside plans, self-hosted deployments, or custom memory allocations.",
		}
	case "/login":
		return routeMeta{Title: "Sign in · Cache Me Outside", Description: "Sign in to your Cache Me Outside console.", NoIndex: true}
	case "/register":
		return routeMeta{Title: "Create account · Cache Me Outside", Description: "Create a Cache Me Outside account.", NoIndex: true}
	case "/verify":
		return routeMeta{Title: "Verify email · Cache Me Outside", Description: "Verify your Cache Me Outside email address.", NoIndex: true}
	case "/forgot":
		return routeMeta{Title: "Reset password · Cache Me Outside", Description: "Reset your Cache Me Outside password.", NoIndex: true}
	default:
		return routeMeta{Title: "Console · Cache Me Outside", Description: "Cache Me Outside management console.", NoIndex: true}
	}
}

var (
	reTitleTag     = regexp.MustCompile("(?i)<title>[^<]*</title>")
	reMetaDescTag  = regexp.MustCompile("(?i)<meta\\s+name=\"description\"[^>]*>")
	reCanonicalTag = regexp.MustCompile("(?i)<link\\s+rel=\"canonical\"[^>]*>")
	reOGTwitterTag = regexp.MustCompile("(?i)<meta\\s+(?:property=\"og:[^\"]+\"|name=\"twitter:[^\"]+\"|name=\"robots\")[^>]*>\\s*")
)

func (s *Server) injectHead(index []byte, clean string, is404 bool) []byte {
	src := string(index)
	headClose := strings.Index(strings.ToLower(src), "</head>")
	if headClose == -1 {
		return index
	}
	origin := s.publicBase()
	m := metaForRoute(clean, is404)
	canonical := origin + clean
	if clean == "/" {
		canonical = origin + "/"
	}
	ogImage := origin + "/og-1200x630-dark.png"

	head := src[:headClose]
	tail := src[headClose:]
	head = reTitleTag.ReplaceAllString(head, "")
	head = reMetaDescTag.ReplaceAllString(head, "")
	head = reCanonicalTag.ReplaceAllString(head, "")
	head = reOGTwitterTag.ReplaceAllString(head, "")

	var b strings.Builder
	b.WriteString("\n<title>" + html.EscapeString(m.Title) + "</title>\n")
	b.WriteString("<meta name=\"description\" content=\"" + html.EscapeString(m.Description) + "\">\n")
	if m.NoIndex {
		b.WriteString("<meta name=\"robots\" content=\"noindex, nofollow\">\n")
	} else {
		b.WriteString("<link rel=\"canonical\" href=\"" + html.EscapeString(canonical) + "\">\n")
		b.WriteString("<meta property=\"og:type\" content=\"website\">\n")
		b.WriteString("<meta property=\"og:site_name\" content=\"Cache Me Outside\">\n")
		b.WriteString("<meta property=\"og:title\" content=\"" + html.EscapeString(m.Title) + "\">\n")
		b.WriteString("<meta property=\"og:description\" content=\"" + html.EscapeString(m.Description) + "\">\n")
		b.WriteString("<meta property=\"og:url\" content=\"" + html.EscapeString(canonical) + "\">\n")
		b.WriteString("<meta property=\"og:image\" content=\"" + html.EscapeString(ogImage) + "\">\n")
		b.WriteString("<meta property=\"og:image:width\" content=\"1200\">\n")
		b.WriteString("<meta property=\"og:image:height\" content=\"630\">\n")
		b.WriteString("<meta name=\"twitter:card\" content=\"summary_large_image\">\n")
		b.WriteString("<meta name=\"twitter:title\" content=\"" + html.EscapeString(m.Title) + "\">\n")
		b.WriteString("<meta name=\"twitter:description\" content=\"" + html.EscapeString(m.Description) + "\">\n")
		b.WriteString("<meta name=\"twitter:image\" content=\"" + html.EscapeString(ogImage) + "\">\n")
		if ld := buildJSONLD(origin, canonical, m); ld != "" {
			b.WriteString("<script type=\"application/ld+json\">" + ld + "</script>\n")
		}
	}
	return []byte(head + b.String() + tail)
}

func buildJSONLD(origin, canonical string, m routeMeta) string {
	org := map[string]any{
		"@type": "Organization",
		"@id":   origin + "/#organization",
		"name":  "GoDesk",
		"url":   origin + "/",
		"logo":  origin + "/og-1200x630-dark.png",
	}
	var graph []any
	if m.IsHome {
		app := map[string]any{
			"@type":               "SoftwareApplication",
			"@id":                 origin + "/#software",
			"name":                "Cache Me Outside",
			"applicationCategory": "DeveloperApplication",
			"operatingSystem":     "Linux, macOS, Windows, Web",
			"url":                 origin + "/",
			"description":         m.Description,
			"image":               origin + "/og-1200x630-dark.png",
			"publisher":           map[string]string{"@id": origin + "/#organization"},
		}
		graph = []any{org, app}
	} else {
		page := map[string]any{
			"@type":       "WebPage",
			"name":        m.Title,
			"url":         canonical,
			"description": m.Description,
			"publisher":   map[string]string{"@id": origin + "/#organization"},
		}
		graph = []any{org, page}
	}
	raw, err := json.Marshal(map[string]any{"@context": "https://schema.org", "@graph": graph})
	if err != nil {
		return ""
	}
	return strings.ReplaceAll(string(raw), "</", "<\\/")
}

// cookiesDoc mirrors the /cookies page in the web app.
func cookiesDoc() legalDoc {
	return legalDoc{Title: "Cookie Policy", Updated: legalUpdated, Sections: []section{
		{"No tracking cookies", "Our analytics record page views and click positions per page without cookies, IP addresses or user identifiers, and we honour Do Not Track and Global Privacy Control signals by recording nothing. We load no third-party advertising or tracking cookies."},
		{"Strictly necessary cookies", "When you sign in, the console sets an HTTP-only, SameSite session cookie and uses a CSRF token to protect your account. These cookies are required for sign-in and security, are not used for advertising, and end when you sign out or the session expires."},
		{"Preferences stored in your browser", "Your light, dark or automatic theme choice is saved in your browser's local storage on your device. It is not a cookie and is never sent to our servers."},
		{"Payments", "Card details are entered on our payment processor's hosted checkout or fields. Any cookies set there are controlled by that processor and are used only to process the payment securely."},
		{"Managing cookies", "You can clear or block cookies in your browser settings. Blocking the session cookie will sign you out of the console. See the Privacy Policy at /privacy for more about the data we handle."},
	}}
}
