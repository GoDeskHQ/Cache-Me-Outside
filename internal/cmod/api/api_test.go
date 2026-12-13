package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/auth"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/billing"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/config"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/mail"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/sms"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

const pw = "a long enough password"

type fakeStripe struct {
	mu       sync.Mutex
	sessions []billing.CheckoutParams
	intents  []int64
}

func (f *fakeStripe) CreateCheckoutSession(_ context.Context, p billing.CheckoutParams) (*billing.CheckoutSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions = append(f.sessions, p)
	return &billing.CheckoutSession{ID: "cs_test", URL: "https://checkout.example/cs_test"}, nil
}
func (f *fakeStripe) CreatePaymentIntent(_ context.Context, amount int64, _, _ string) (*billing.PaymentIntent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.intents = append(f.intents, amount)
	return &billing.PaymentIntent{ID: "pi_test", ClientSecret: "pi_test_secret"}, nil
}

type fakeNMI struct{ tokens []string }

func (f *fakeNMI) Sale(_ context.Context, tok string, _ int64, _ string) (string, error) {
	f.tokens = append(f.tokens, tok)
	return "tx1", nil
}

type fakeEnc struct{ created, destroyed []string }

func (f *fakeEnc) Name() string { return "encryptoglyph" }
func (f *fakeEnc) CreateKey(_ context.Context, subj string) (string, error) {
	f.created = append(f.created, subj)
	return "ref-1", nil
}
func (f *fakeEnc) DestroyKey(_ context.Context, ref string) error {
	f.destroyed = append(f.destroyed, ref)
	return nil
}

type env struct {
	t      *testing.T
	srv    *httptest.Server
	s      *Server
	db     *store.DB
	mail   *mail.Memory
	stripe *fakeStripe
	nmi    *fakeNMI
	enc    *fakeEnc
}

func newEnv(t *testing.T, mut func(*config.Config)) *env {
	t.Helper()
	auth.Params.Memory, auth.Params.Time = 8*1024, 1
	cfg, err := config.Load(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	cfg.SecureCookies = false
	cfg.PublicURL = "https://cache.example"
	cfg.StripeWebhookSecret = "whsec_test"
	cfg.StripePublishableKey = "pk_test"
	cfg.StripePrices = map[string]string{"starter": "price_s", "standard": "price_m", "pro": "price_p"}
	cfg.PlanPriceCents = map[string]int64{"starter": 900, "standard": 2900, "pro": 9900}
	cfg.Currency = "usd"
	cfg.NodeToken = "node-secret"
	if mut != nil {
		mut(&cfg)
	}
	db, err := store.Open("sqlite://" + t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, db: db, mail: &mail.Memory{}, stripe: &fakeStripe{}, nmi: &fakeNMI{}, enc: &fakeEnc{}}
	sv := Server{Cfg: cfg, DB: db, Mailer: e.mail, Stripe: e.stripe, Enc: e.enc}
	if cfg.NMIEnabled() {
		sv.NMI = e.nmi
	}
	e.s = New(sv)
	e.s.SetRateLimit(10000, time.Minute)
	e.srv = httptest.NewServer(e.s.Handler())
	t.Cleanup(e.srv.Close)
	return e
}

type client struct {
	e      *env
	hc     *http.Client
	csrf   string
	bearer string
}

func (e *env) client() *client {
	jar, _ := cookiejar.New(nil)
	return &client{e: e, hc: &http.Client{Jar: jar}}
}

type resp struct {
	code int
	h    http.Header
	raw  string
	m    map[string]any
}

func (c *client) do(method, path string, body any, hdr ...string) resp {
	c.e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.e.srv.URL+path, rd)
	req.Header.Set("Content-Type", "application/json")
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	if c.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	r, err := c.hc.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	out := resp{code: r.StatusCode, h: r.Header, raw: string(b)}
	_ = json.Unmarshal(b, &out.m)
	return out
}

func (r resp) want(t *testing.T, code int) resp {
	t.Helper()
	if r.code != code {
		t.Fatalf("status %d, want %d: %s", r.code, code, r.raw)
	}
	return r
}

func (r resp) obj(k string) map[string]any { m, _ := r.m[k].(map[string]any); return m }

var codeRe = regexp.MustCompile(`\b\d{6}\b`)

func (e *env) lastCode(email string) string {
	e.t.Helper()
	m, ok := e.mail.Last(email)
	if !ok {
		e.t.Fatalf("no mail to %s", email)
	}
	return codeRe.FindString(m.Body)
}

// register + verify + login; returns a cookie-session client.
func (e *env) user(email string) *client {
	e.t.Helper()
	c := e.client()
	r := c.do("POST", "/api/auth/register", map[string]any{"email": email, "password": pw}).want(e.t, 201)
	c.do("POST", "/api/auth/verify-email", map[string]any{"email": email, "verification_id": r.m["verification_id"], "code": e.lastCode(email)}).want(e.t, 200)
	l := c.do("POST", "/api/auth/login", map[string]any{"email": email, "password": pw}).want(e.t, 200)
	c.csrf, _ = l.m["csrf_token"].(string)
	return c
}

func TestHealthAndHeaders(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.TrustProxy = true })
	c := e.client()
	r := c.do("GET", "/api/health", nil).want(t, 200)
	if strings.TrimSpace(r.raw) != `{"status":"ok"}` {
		t.Fatalf("health body leaks detail: %s", r.raw)
	}
	for k, v := range map[string]string{"Cache-Control": "no-store", "X-Robots-Tag": "noindex, nofollow", "X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Referrer-Policy": "strict-origin-when-cross-origin"} {
		if r.h.Get(k) != v {
			t.Errorf("%s = %q", k, r.h.Get(k))
		}
	}
	if !strings.Contains(r.h.Get("Content-Security-Policy"), "default-src 'none'") || r.h.Get("Strict-Transport-Security") != "" {
		t.Error("CSP missing or HSTS on plain http")
	}
	if c.do("GET", "/api/health", nil, "X-Forwarded-Proto", "https").h.Get("Strict-Transport-Security") == "" {
		t.Error("HSTS missing behind TLS proxy")
	}
	c.do("GET", "/api/nope", nil).want(t, 404)
}

func TestLegalAndSecurityTxt(t *testing.T) {
	e := newEnv(t, nil)
	c := e.client()
	terms := c.do("GET", "/api/legal/terms", nil).want(t, 200).raw
	for _, s := range []string{"SMS messaging terms", "STOP", "HELP", "Message and data rates"} {
		if !strings.Contains(terms, s) {
			t.Errorf("terms missing %q", s)
		}
	}
	c.do("GET", "/api/legal/privacy", nil).want(t, 200)
	st := c.do("GET", "/.well-known/security.txt", nil).want(t, 200).raw
	if !strings.Contains(st, "Contact: mailto:") || !strings.Contains(st, "Expires: ") || !strings.Contains(st, "Canonical: https://cache.example/.well-known/security.txt") {
		t.Fatalf("security.txt: %s", st)
	}
}

func TestRegisterVerifyAndAdminRules(t *testing.T) {
	e := newEnv(t, nil)
	c := e.client()
	c.do("POST", "/api/auth/register", map[string]any{"email": "x@cache.example", "password": "short"}).want(t, 400)
	c.do("POST", "/api/auth/register", map[string]any{"email": "not-an-email", "password": pw}).want(t, 400)
	r := c.do("POST", "/api/auth/register", map[string]any{"email": "Admin@CacheMeOutside.io", "password": pw}).want(t, 201)
	if r.obj("user")["role"] != "user" {
		t.Fatal("admin role before verification")
	}
	c.do("POST", "/api/auth/register", map[string]any{"email": "admin@cachemeoutside.io", "password": pw}).want(t, 409)
	c.do("POST", "/api/auth/verify-email", map[string]any{"email": "admin@cachemeoutside.io", "verification_id": r.m["verification_id"], "code": "000000x"}).want(t, 400)
	v := c.do("POST", "/api/auth/verify-email", map[string]any{"email": "admin@cachemeoutside.io", "verification_id": r.m["verification_id"], "code": e.lastCode("admin@cachemeoutside.io")}).want(t, 200)
	if v.obj("user")["role"] != "admin" {
		t.Fatalf("configured admin not promoted: %s", v.raw)
	}
	l := c.do("POST", "/api/auth/login", map[string]any{"email": "admin@cachemeoutside.io", "password": pw}).want(t, 200)
	c.csrf = l.m["csrf_token"].(string)
	c.do("GET", "/api/admin/users", nil).want(t, 200)

	g := e.user("admin@godesk.io")
	if me := g.do("GET", "/api/account", nil).want(t, 200); me.m["is_admin"] != false || me.obj("user")["role"] != "user" {
		t.Fatalf("reserved address got admin: %s", me.raw)
	}
	g.do("GET", "/api/admin/coupons", nil).want(t, 403)
	// defense in depth: even a forced admin role is refused for that address
	u, _ := e.db.UserByEmail(context.Background(), "admin@godesk.io")
	_ = e.db.SetUserFlags(context.Background(), u.ID, "admin", true, false)
	g.do("GET", "/api/admin/coupons", nil).want(t, 403)
	e.client().do("GET", "/api/admin/coupons", nil).want(t, 401)
	if _, err := config.Load(func(k string) string {
		if k == "CMO_ADMIN_EMAIL" {
			return "admin@godesk.io"
		}
		return ""
	}); err == nil {
		t.Fatal("config accepted the reserved admin address")
	}
}

func TestSessionsCSRFAndTokens(t *testing.T) {
	e := newEnv(t, nil)
	c := e.user("dev@cache.example")
	csrf := c.csrf
	c.csrf = ""
	c.do("POST", "/api/account/tokens", map[string]any{"name": "cli"}).want(t, 403)
	c.csrf = csrf
	tok := c.do("POST", "/api/account/tokens", map[string]any{"name": "cli"}).want(t, 201)
	b := e.client()
	b.bearer = tok.m["token"].(string)
	b.do("GET", "/api/account", nil).want(t, 200)
	b.do("POST", "/api/instances", map[string]any{"name": "via-token"}).want(t, 201) // bearer needs no CSRF
	if n := len(c.do("GET", "/api/account/tokens", nil).want(t, 200).m["tokens"].([]any)); n != 1 {
		t.Fatalf("tokens %d", n)
	}
	c.do("DELETE", "/api/account/tokens/"+tok.obj("token_info")["id"].(string), nil).want(t, 204)
	b.do("GET", "/api/account", nil).want(t, 401)
	// CLI login straight to a token
	l := e.client().do("POST", "/api/auth/login", map[string]any{"email": "dev@cache.example", "password": pw, "issue_token": true}).want(t, 200)
	if !strings.HasPrefix(l.m["token"].(string), "cmo_pat_") {
		t.Fatal("no token")
	}
	e.client().do("POST", "/api/auth/login", map[string]any{"email": "dev@cache.example", "password": "a wrong password!"}).want(t, 401)
	e.client().do("POST", "/api/auth/login", map[string]any{"email": "nobody@cache.example", "password": pw}).want(t, 401)
	c.do("POST", "/api/auth/logout", nil).want(t, 204)
	c.do("GET", "/api/account", nil).want(t, 401)
}

func TestEmail2FA(t *testing.T) {
	e := newEnv(t, nil)
	c := e.user("twofa@cache.example")
	if c.do("GET", "/api/account/2fa", nil).want(t, 200).m["enabled"] != false {
		t.Fatal("2FA must default off")
	}
	c.do("PUT", "/api/account/2fa", map[string]any{"enabled": true}).want(t, 200)
	n := e.client()
	r := n.do("POST", "/api/auth/login", map[string]any{"email": "twofa@cache.example", "password": pw}).want(t, 202)
	if r.m["two_factor_required"] != true || r.m["csrf_token"] != nil {
		t.Fatalf("2FA not enforced: %s", r.raw)
	}
	n.do("GET", "/api/account", nil).want(t, 401)
	n.do("POST", "/api/auth/login/2fa", map[string]any{"email": "twofa@cache.example", "challenge_id": r.m["challenge_id"], "code": "12345"}).want(t, 401)
	ok := n.do("POST", "/api/auth/login/2fa", map[string]any{"email": "twofa@cache.example", "challenge_id": r.m["challenge_id"], "code": e.lastCode("twofa@cache.example")}).want(t, 200)
	n.csrf = ok.m["csrf_token"].(string)
	n.do("GET", "/api/account", nil).want(t, 200)
	// codes are single use
	n.do("POST", "/api/auth/login/2fa", map[string]any{"email": "twofa@cache.example", "challenge_id": r.m["challenge_id"], "code": e.lastCode("twofa@cache.example")}).want(t, 401)
	n.do("PUT", "/api/account/2fa", map[string]any{"enabled": false}).want(t, 200)
	e.client().do("POST", "/api/auth/login", map[string]any{"email": "twofa@cache.example", "password": pw}).want(t, 200)

	// without a mailer, 2FA cannot be turned on
	e.s.Mailer = mail.Disabled{}
	c.do("PUT", "/api/account/2fa", map[string]any{"enabled": true}).want(t, 409)
}

func TestSMSConsentAndGuard(t *testing.T) {
	e := newEnv(t, nil)
	c := e.client()
	c.do("POST", "/api/auth/register", map[string]any{"email": "sms@cache.example", "password": pw, "sms_consent": true}).want(t, 400)
	c.do("POST", "/api/auth/register", map[string]any{"email": "sms@cache.example", "password": pw, "sms_consent": true, "phone": "+15555550100"}).want(t, 201)
	c.do("POST", "/api/auth/register", map[string]any{"email": "nosms@cache.example", "password": pw}).want(t, 201)
	ctx := context.Background()
	u, _ := e.db.UserByEmail(ctx, "sms@cache.example")
	if !u.SMSConsent || u.SMSConsentAt == nil || u.SMSConsentIP == "" {
		t.Fatalf("consent not stored: %+v", u)
	}
	if err := sms.Guard(u); err != nil {
		t.Fatal(err)
	}
	n, _ := e.db.UserByEmail(ctx, "nosms@cache.example")
	if sms.Guard(n) != sms.ErrNoConsent {
		t.Fatal("guard allowed a user without consent")
	}
	svc := sms.Service{DB: e.db, Sender: sms.NoProvider{}}
	if svc.SendToUser(ctx, n.ID, "hi") != sms.ErrNoConsent || svc.SendToUser(ctx, u.ID, "hi") != sms.ErrNoProvider {
		t.Fatal("send guard order")
	}
	_ = e.db.SetSMSConsent(ctx, u.ID, false, "198.51.100.7", u.Phone)
	if svc.SendToUser(ctx, u.ID, "hi") != sms.ErrNoConsent {
		t.Fatal("revoked consent not honoured")
	}
}

func TestCouponsAndGodMode(t *testing.T) {
	e := newEnv(t, nil)
	a := e.user("admin@cachemeoutside.io")
	u := e.user("buyer@cache.example")
	u.do("GET", "/api/admin/coupons", nil).want(t, 403)
	list := a.do("GET", "/api/admin/coupons", nil).want(t, 200).m["coupons"].([]any)
	gm := list[0].(map[string]any)
	if gm["code"] != "GodMode" || gm["percent_off"] != float64(100) || gm["max_uses"] != float64(10) || gm["enabled"] != true {
		t.Fatalf("GodMode seed: %v", gm)
	}
	r := u.do("POST", "/api/billing/checkout", map[string]any{"plan": "pro", "coupon": "godmode"}).want(t, 200)
	if r.m["payment_required"] != false || r.obj("subscription")["status"] != "active" || len(e.stripe.sessions) != 0 {
		t.Fatalf("100%% coupon must skip the card: %s", r.raw)
	}
	a.do("PATCH", "/api/admin/coupons/GodMode", map[string]any{"max_uses": 1}).want(t, 200)
	u.do("POST", "/api/billing/checkout", map[string]any{"plan": "pro", "coupon": "GodMode"}).want(t, 409)
	a.do("DELETE", "/api/admin/coupons/GodMode", nil).want(t, 409)
	a.do("POST", "/api/admin/coupons", map[string]any{"code": "SPRING25", "percent_off": 25, "max_uses": 5}).want(t, 201)
	a.do("POST", "/api/admin/coupons", map[string]any{"code": "spring25", "percent_off": 10}).want(t, 409)
	a.do("POST", "/api/admin/coupons", map[string]any{"code": "BAD", "percent_off": 150}).want(t, 400)
	co := u.do("POST", "/api/billing/checkout", map[string]any{"plan": "starter", "coupon": "spring25"}).want(t, 200)
	if co.m["checkout_url"] != "https://checkout.example/cs_test" || e.stripe.sessions[0].PercentOff != 25 || e.stripe.sessions[0].PriceID != "price_s" {
		t.Fatalf("checkout: %s %+v", co.raw, e.stripe.sessions)
	}
	a.do("PATCH", "/api/admin/coupons/SPRING25", map[string]any{"enabled": false}).want(t, 200)
	u.do("POST", "/api/billing/checkout", map[string]any{"plan": "starter", "coupon": "SPRING25"}).want(t, 409)
	a.do("DELETE", "/api/admin/coupons/SPRING25", nil).want(t, 204)
	u.do("POST", "/api/billing/checkout", map[string]any{"plan": "gold"}).want(t, 400)
	cfg := u.do("GET", "/api/billing/config", nil).want(t, 200)
	if cfg.m["backup_gateway"] != "" || cfg.m["stripe_publishable_key"] != "pk_test" {
		t.Fatalf("billing config: %s", cfg.raw)
	}
}

func TestStripeWebhookActivates(t *testing.T) {
	e := newEnv(t, nil)
	u := e.user("pay@cache.example")
	pi := u.do("POST", "/api/billing/payment-intent", map[string]any{"plan": "standard"}).want(t, 200)
	if pi.m["client_secret"] != "pi_test_secret" || e.stripe.intents[0] != 2900 {
		t.Fatalf("intent: %s", pi.raw)
	}
	subID := pi.m["subscription_id"].(string)
	body := []byte(fmt.Sprintf(`{"id":"evt_1","type":"payment_intent.succeeded","data":{"object":{"metadata":{"cmo_subscription":"%s"}}}}`, subID))
	post := func(sig string) int {
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/billing/stripe/webhook", bytes.NewReader(body))
		req.Header.Set("Stripe-Signature", sig)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	if post("t=1,v1=bad") != 400 {
		t.Fatal("unsigned webhook accepted")
	}
	ts := time.Now().Unix()
	sig := fmt.Sprintf("t=%d,v1=%s", ts, billing.SignStripe(body, "whsec_test", ts))
	if post(sig) != 200 || post(sig) != 200 {
		t.Fatal("signed webhook rejected")
	}
	subs := u.do("GET", "/api/user/subscriptions", nil).want(t, 200).m["subscriptions"].([]any)
	if subs[0].(map[string]any)["status"] != "active" {
		t.Fatalf("not activated: %v", subs)
	}
}

func TestNMIBackupGateway(t *testing.T) {
	off := newEnv(t, nil)
	off.user("n@cache.example").do("POST", "/api/billing/nmi/charge", map[string]any{"plan": "pro", "payment_token": "tok"}).want(t, 404)

	e := newEnv(t, func(c *config.Config) {
		c.PaymentBackupGateway, c.NMISecurityKey, c.NMITokenizationKey = "nmi", "sec", "tokkey"
	})
	u := e.user("n@cache.example")
	if u.do("GET", "/api/billing/config", nil).m["backup_gateway"] != "nmi" {
		t.Fatal("backup gateway not advertised")
	}
	u.do("POST", "/api/billing/nmi/charge", map[string]any{"plan": "pro", "payment_token": "tok", "ccnumber": "4111111111111111"}).want(t, 400)
	u.do("POST", "/api/billing/nmi/charge", map[string]any{"plan": "pro"}).want(t, 400)
	r := u.do("POST", "/api/billing/nmi/charge", map[string]any{"plan": "pro", "payment_token": "tok_collectjs"}).want(t, 200)
	if r.m["paid"] != true || len(e.nmi.tokens) != 1 {
		t.Fatalf("nmi: %s", r.raw)
	}
}

func TestCRMLeadsAndHeatmap(t *testing.T) {
	e := newEnv(t, nil)
	pub := e.client()
	pub.do("POST", "/api/contact", map[string]any{"name": "Pat", "email": "pat@example.com", "message": "Need a cache"}).want(t, 201)
	pub.do("POST", "/api/contact", map[string]any{"name": "Bot", "email": "b@example.com", "message": "x", "website": "spam"}).want(t, 201)
	pub.do("POST", "/api/contact", map[string]any{"name": "", "email": "bad", "message": ""}).want(t, 400)
	a := e.user("admin@cachemeoutside.io")
	e.user("u@cache.example").do("GET", "/api/admin/crm/leads", nil).want(t, 403)
	leads := a.do("GET", "/api/admin/crm/leads", nil).want(t, 200).m["leads"].([]any)
	if len(leads) != 1 {
		t.Fatalf("honeypot or lead flow broken: %d", len(leads))
	}
	id := leads[0].(map[string]any)["id"].(string)
	l := a.do("PATCH", "/api/admin/crm/leads/"+id, map[string]any{"status": "qualified", "note": "call back"}).want(t, 200)
	if l.m["status"] != "qualified" || len(l.m["notes"].([]any)) != 1 {
		t.Fatalf("patch: %s", l.raw)
	}
	a.do("PATCH", "/api/admin/crm/leads/"+id, map[string]any{"status": "bogus"}).want(t, 400)
	if a.do("DELETE", "/api/admin/crm/leads/"+id, nil).want(t, 200).m["undo"] == nil {
		t.Fatal("no undo link")
	}
	if len(a.do("GET", "/api/admin/crm/leads", nil).m["leads"].([]any)) != 0 || len(a.do("GET", "/api/admin/crm/leads?include_deleted=1", nil).m["leads"].([]any)) != 1 {
		t.Fatal("soft delete")
	}
	a.do("POST", "/api/admin/crm/leads/"+id+"/restore", nil).want(t, 200)
	if len(a.do("GET", "/api/admin/crm/leads?status=qualified", nil).m["leads"].([]any)) != 1 {
		t.Fatal("restore")
	}

	pub.do("POST", "/api/analytics/event", map[string]any{"kind": "pageview", "path": "/pricing?ref=x", "vw": 1440}).want(t, 204)
	for i := 0; i < 3; i++ {
		pub.do("POST", "/api/analytics/event", map[string]any{"kind": "click", "path": "/pricing", "vw": 1400, "x": 10, "y": 990}).want(t, 204)
	}
	pub.do("POST", "/api/analytics/event", map[string]any{"kind": "click", "path": "/pricing", "vw": 1440, "x": 5000, "y": 1}).want(t, 400)
	pub.do("POST", "/api/analytics/event", map[string]any{"kind": "click", "path": "/pricing", "vw": 1440, "x": 1, "y": 1}, "Sec-GPC", "1").want(t, 204)
	h := a.do("GET", "/api/admin/heatmap?path=/pricing&grid=10&vw=1440", nil).want(t, 200)
	if h.m["pageviews"] != float64(1) || h.m["clicks"] != float64(3) {
		t.Fatalf("heatmap: %s", h.raw)
	}
	cell := h.m["cells"].([]any)[0].(map[string]any)
	if cell["col"] != float64(0) || cell["row"] != float64(9) || cell["count"] != float64(3) {
		t.Fatalf("cell: %v", cell)
	}
	a.do("GET", "/api/admin/heatmap?from=yesterday", nil).want(t, 400)
}

func TestInstancesScopedToOwner(t *testing.T) {
	e := newEnv(t, nil)
	u := e.user("owner@cache.example")
	o := e.user("other@cache.example")
	in := u.do("POST", "/api/instances", map[string]any{"name": "sessions", "memory_mb": 512, "encrypted": true}).want(t, 201)
	id := in.m["id"].(string)
	if in.m["encrypted"] != true || in.m["encryption_provider"] != "encryptoglyph" || in.m["encryption_key_ref"] != nil {
		t.Fatalf("create: %s", in.raw)
	}
	u.do("POST", "/api/instances", map[string]any{"name": "sessions"}).want(t, 409)
	u.do("POST", "/api/instances", map[string]any{"name": "Bad Name!"}).want(t, 400)
	o.do("GET", "/api/instances/"+id, nil).want(t, 404)
	o.do("DELETE", "/api/instances/"+id+"?confirm=sessions", nil).want(t, 404)
	if len(o.do("GET", "/api/instances", nil).m["instances"].([]any)) != 0 {
		t.Fatal("other user sees instances")
	}
	cfg := u.do("PATCH", "/api/instances/"+id+"/config", map[string]any{"eviction_policy": "allkeys-lfu", "settings": map[string]string{"maxclients": "500"}}).want(t, 200)
	if cfg.m["eviction_policy"] != "allkeys-lfu" || cfg.obj("settings")["maxclients"] != "500" {
		t.Fatalf("config: %s", cfg.raw)
	}
	u.do("PATCH", "/api/instances/"+id+"/config", map[string]any{"settings": map[string]string{"requirepass": "x"}}).want(t, 400)
	if u.do("POST", "/api/instances/"+id+"/stop", nil).want(t, 200).m["status"] != "stopped" || u.do("POST", "/api/instances/"+id+"/start", nil).want(t, 200).m["status"] != "running" {
		t.Fatal("start/stop")
	}
	if u.do("GET", "/api/instances/"+id+"/metrics", nil).want(t, 200).m["max_memory_bytes"] != float64(512<<20) {
		t.Fatal("metrics")
	}
	acl := u.do("POST", "/api/instances/"+id+"/acl-users", map[string]any{"username": "app"}).want(t, 201)
	if len(acl.m["password"].(string)) != 48 {
		t.Fatal("acl password")
	}
	u.do("POST", "/api/instances/"+id+"/acl-users", map[string]any{"username": "evil", "rules": "on >pass"}).want(t, 400)
	if len(u.do("GET", "/api/instances/"+id+"/acl-users", nil).m["acl_users"].([]any)) != 1 {
		t.Fatal("acl list")
	}
	u.do("DELETE", "/api/instances/"+id+"/acl-users/app", nil).want(t, 204)
	k := u.do("POST", "/api/instances/"+id+"/keys", map[string]any{"scope": "ro", "prefix": "cache:"}).want(t, 201)
	kid := k.obj("key")["id"].(string)
	if !regexp.MustCompile(`^key-[0-9a-f]{12}$`).MatchString(kid) || !strings.HasPrefix(k.m["secret"].(string), "cmo_ik_") {
		t.Fatalf("key: %s", k.raw)
	}
	u.do("POST", "/api/instances/"+id+"/keys", map[string]any{"scope": "admin"}).want(t, 400)
	u.do("DELETE", "/api/instances/"+id+"/keys/"+kid, nil).want(t, 204)
	u.do("DELETE", "/api/instances/"+id, nil).want(t, 428)
	u.do("DELETE", "/api/instances/"+id+"?confirm=sessions", nil).want(t, 204)
	if len(e.enc.destroyed) != 1 || e.enc.destroyed[0] != "ref-1" {
		t.Fatal("encryption key not destroyed")
	}
}

func TestOpsOverviewAndHeartbeat(t *testing.T) {
	e := newEnv(t, nil)
	n := e.client()
	n.do("POST", "/api/nodes/heartbeat", map[string]any{"name": "node-a", "version": "1.0.0", "healthy": true}).want(t, 401)
	n.bearer = "node-secret"
	n.do("POST", "/api/nodes/heartbeat", map[string]any{"name": "node-a", "version": "1.0.0", "healthy": true}).want(t, 204)
	u := e.user("ops@cache.example")
	u.do("POST", "/api/instances", map[string]any{"name": "one"}).want(t, 201)
	u.do("GET", "/api/admin/ops", nil).want(t, 403)
	a := e.user("admin@cachemeoutside.io")
	ops := a.do("GET", "/api/admin/ops", nil).want(t, 200)
	if ops.obj("nodes")["healthy"] != float64(1) || ops.obj("instances")["total"] != float64(1) || ops.obj("updater")["self_update_enabled"] != false {
		t.Fatalf("ops: %s", ops.raw)
	}
}

func TestRateLimit(t *testing.T) {
	e := newEnv(t, nil)
	e.s.SetRateLimit(2, time.Minute)
	c := e.client()
	for i := 0; i < 2; i++ {
		c.do("POST", "/api/auth/login", map[string]any{"email": "x@cache.example", "password": pw}).want(t, 401)
	}
	c.do("POST", "/api/auth/login", map[string]any{"email": "x@cache.example", "password": pw}).want(t, 429)
}

func TestNodeDesiredAndReport(t *testing.T) {
	e := newEnv(t, nil)
	u := e.user("agent@cache.example")
	id := u.do("POST", "/api/instances", map[string]any{"name": "live", "encrypted": true}).want(t, 201).m["id"].(string)
	n := e.client()
	n.do("GET", "/api/nodes/desired", nil).want(t, 401)
	n.bearer = "node-secret"
	d := n.do("GET", "/api/nodes/desired", nil).want(t, 200)
	inst := d.m["instances"].([]any)[0].(map[string]any)
	if inst["id"] != id || inst["encryption_key_ref"] != "ref-1" || inst["status"] != "running" {
		t.Fatalf("desired: %s", d.raw)
	}
	n.do("POST", "/api/nodes/report", map[string]any{"node": "node-a", "instances": []map[string]any{{"instance_id": id, "status": "bogus"}}}).want(t, 400)
	r := n.do("POST", "/api/nodes/report", map[string]any{"node": "node-a", "instances": []map[string]any{
		{"instance_id": id, "status": "running", "used_memory_bytes": 1048576, "max_memory_bytes": 268435456, "keys": 42, "ops_per_sec": 12.5, "hit_ratio": 0.9, "connected_clients": 3},
		{"instance_id": "unknown", "status": "running"},
	}}).want(t, 200)
	if r.m["accepted"] != float64(1) {
		t.Fatalf("report: %s", r.raw)
	}
	m := u.do("GET", "/api/instances/"+id+"/metrics", nil).want(t, 200)
	if m.m["source"] != "agent" || m.m["keys"] != float64(42) {
		t.Fatalf("metrics: %s", m.raw)
	}
	e.user("other2@cache.example").do("GET", "/api/instances/"+id+"/metrics", nil).want(t, 404)
}
