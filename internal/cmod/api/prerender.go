package api

import (
	"encoding/json"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/config"
)

var footerYear = regexp.MustCompile(`(© <!-- -->)\d{4}(<!-- --> Cache Me Outside)`)

const pricingLoading = `<p class="muted">Loading plans…</p>`

// prerenderedPage returns the build-time React render of a public info page
// (web/dist/prerender/<route>.html) so the full page paints before the bundle
// loads and the client can hydrate it. For /pricing it also returns the plan
// list as JSON, which the page puts on #root for the client's first render.
// ok is false when the build has no prerendered file; callers then fall back
// to the older text-only shells.
func (s *Server) prerenderedPage(clean string) (doc string, plans string, ok bool) {
	if clean != "/" {
		clean = strings.TrimRight(clean, "/")
	}
	switch clean {
	case "/pricing", "/about", "/trust", "/security", "/privacy", "/terms", "/cookies", "/contact":
	default:
		return "", "", false
	}
	raw, err := os.ReadFile(filepath.Join(s.WebDir, "prerender", strings.TrimPrefix(clean, "/")+".html"))
	if err != nil {
		return "", "", false
	}
	doc = string(raw)
	doc = footerYear.ReplaceAllString(doc, "${1}"+strconv.Itoa(time.Now().Year())+"${2}")
	if clean == "/pricing" {
		list := make([]map[string]any, 0, len(config.Plans))
		for _, p := range config.Plans {
			list = append(list, map[string]any{"plan": p, "price_cents": s.Cfg.PlanPriceCents[p], "currency": s.Cfg.Currency})
		}
		if b, err := json.Marshal(list); err == nil {
			plans = string(b)
		}
		doc = strings.Replace(doc, pricingLoading, s.planCardsHTML(), 1)
	}
	return doc, plans, true
}

var planCopy = map[string]struct {
	mem, blurb string
	points     []string
}{
	"starter":  {"256 MB", "One cache for a side project or a staging stack.", []string{"1 instance", "ACL users and scoped keys", "Daily metrics"}},
	"standard": {"2 GB", "Production caching for a single product team.", []string{"5 instances", "Encryption at rest", "Per-instance config and eviction"}},
	"pro":      {"16 GB", "Several services, strict keys, and room to grow.", []string{"25 instances", "Priority support", "Everything in Standard"}},
}

// planMoney mirrors the web app's money(): en-US currency, no decimals for
// whole amounts.
func planMoney(cents int64, currency string) string {
	if currency == "" {
		currency = "usd"
	}
	sym := strings.ToUpper(currency)
	if sym == "USD" {
		sym = "$"
	}
	whole := cents / 100
	digits := strconv.FormatInt(whole, 10)
	var g strings.Builder
	for i, c := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			g.WriteByte(',')
		}
		g.WriteRune(c)
	}
	out := sym + g.String()
	if cents%100 != 0 {
		out += "." + strconv.FormatInt(cents%100+100, 10)[1:]
	}
	if sym != "$" {
		out = strings.ToUpper(currency) + "\u00a0" + out
	}
	return out
}

// planCardsHTML renders the pricing cards exactly as PlanCards does in the
// web app (same classes, order and text), so hydration matches.
func (s *Server) planCardsHTML() string {
	var b strings.Builder
	b.WriteString(`<div class="plans">`)
	for i, p := range config.Plans {
		c := planCopy[p]
		cents := s.Cfg.PlanPriceCents[p]
		cls := "plan surface"
		if i == 1 {
			cls += " plan--featured"
		}
		name := p
		if len(name) > 0 {
			name = strings.ToUpper(name[:1]) + name[1:]
		}
		b.WriteString(`<article class="` + cls + `"><header><h2 class="plan__name">` + html.EscapeString(name) + `</h2><span class="plan__mem">` + c.mem + `</span></header><p class="plan__price">`)
		if cents > 0 {
			b.WriteString(html.EscapeString(planMoney(cents, s.Cfg.Currency)) + `<small>/month</small>`)
		} else {
			b.WriteString(`<small>Contact us</small>`)
		}
		b.WriteString(`</p><p class="muted">` + c.blurb + `</p><ul>`)
		for _, pt := range c.points {
			b.WriteString(`<li>` + pt + `</li>`)
		}
		btn := "btn"
		if i == 1 {
			btn = "btn btn--primary"
		}
		b.WriteString(`</ul><a href="/register?plan=` + p + `" class="` + btn + `">Start with <!-- -->` + p + `</a></article>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}
