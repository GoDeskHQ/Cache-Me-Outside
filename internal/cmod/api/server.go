// Package api is the cmod HTTP JSON API.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/auth"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/billing"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/config"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/encryption"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/mail"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/provision"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

const (
	sessionCookie = "cmo_session"
	sessionTTL    = 14 * 24 * time.Hour
	tokenPrefix   = "cmo_pat_"
	codeTTL       = 600 // seconds
)

type Server struct {
	Cfg     config.Config
	DB      *store.DB
	Mailer  mail.Mailer
	Stripe  billing.Stripe // nil when Stripe is not configured
	NMI     billing.NMI    // nil unless the backup gateway is on
	Enc     encryption.Provider
	MemKey  encryption.MemoryKeyProvider
	Prov    provision.Provisioner
	Log     *slog.Logger
	WebDir  string // built web app (web/dist); empty serves the API only
	limiter *limiter
}

// New wires defaults for anything left nil.
func New(s Server) *Server {
	if s.Mailer == nil {
		s.Mailer = mail.Disabled{}
	}
	if s.Enc == nil {
		s.Enc = encryption.None{}
	}
	if s.Prov == nil {
		s.Prov = provision.Ledger{}
	}
	if s.Log == nil {
		s.Log = slog.Default()
	}
	if s.limiter == nil {
		s.limiter = newLimiter(20, time.Minute)
	}
	return &s
}

func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/health", s.health)
	s.accessRoutes(m)
	m.HandleFunc("GET /api/legal/privacy", s.privacy)
	m.HandleFunc("GET /api/legal/terms", s.terms)
	m.HandleFunc("GET /.well-known/security.txt", s.securityTxt)

	m.HandleFunc("POST /api/auth/register", s.limit(s.register))
	m.HandleFunc("POST /api/auth/verify-email", s.limit(s.verifyEmail))
	m.HandleFunc("POST /api/auth/resend-verification", s.limit(s.resendVerification))
	m.HandleFunc("POST /api/auth/login", s.limit(s.login))
	m.HandleFunc("POST /api/auth/login/2fa", s.limit(s.login2FA))
	m.HandleFunc("POST /api/auth/password/forgot", s.limit(s.forgotPassword))
	m.HandleFunc("POST /api/auth/password/reset", s.limit(s.resetPassword))
	m.HandleFunc("POST /api/auth/logout", s.logout)

	m.HandleFunc("GET /api/account", s.authed(s.me))
	m.HandleFunc("GET /api/session", s.session)
	m.HandleFunc("PATCH /api/account/profile", s.authed(s.audited("account.profile_update", s.profile)))
	m.HandleFunc("GET /api/account/2fa", s.authed(s.get2FA))
	m.HandleFunc("PUT /api/account/2fa", s.authed(s.audited("account.2fa_change", s.put2FA)))
	m.HandleFunc("GET /api/account/tokens", s.authed(s.listTokens))
	m.HandleFunc("POST /api/account/tokens", s.authed(s.audited("account.token_create", s.createToken)))
	m.HandleFunc("DELETE /api/account/tokens/{id}", s.authed(s.audited("account.token_revoke", s.deleteToken)))
	m.HandleFunc("GET /api/account/activity", s.authed(s.myActivity))
	m.HandleFunc("GET /api/user/subscriptions", s.authed(s.mySubscriptions))

	m.HandleFunc("GET /api/billing/config", s.billingConfig)
	m.HandleFunc("POST /api/billing/checkout", s.authed(s.checkout))
	m.HandleFunc("POST /api/billing/payment-intent", s.authed(s.paymentIntent))
	m.HandleFunc("POST /api/billing/nmi/charge", s.authed(s.nmiCharge))
	m.HandleFunc("POST /api/billing/stripe/webhook", s.stripeWebhook)

	m.HandleFunc("POST /api/contact", s.limit(s.contact))
	m.HandleFunc("POST /api/analytics/event", s.analyticsEvent)

	m.HandleFunc("GET /api/admin/coupons", s.admin(s.listCoupons))
	m.HandleFunc("POST /api/admin/coupons", s.admin(s.audited("admin.coupon_create", s.createCoupon)))
	m.HandleFunc("PATCH /api/admin/coupons/{code}", s.admin(s.audited("admin.coupon_update", s.updateCoupon)))
	m.HandleFunc("DELETE /api/admin/coupons/{code}", s.admin(s.audited("admin.coupon_delete", s.deleteCoupon)))
	m.HandleFunc("GET /api/admin/heatmap", s.admin(s.heatmap))
	m.HandleFunc("GET /api/admin/crm/leads", s.admin(s.listLeads))
	m.HandleFunc("GET /api/admin/crm/leads/{id}", s.admin(s.getLead))
	m.HandleFunc("PATCH /api/admin/crm/leads/{id}", s.admin(s.audited("admin.lead_update", s.patchLead)))
	m.HandleFunc("DELETE /api/admin/crm/leads/{id}", s.admin(s.audited("admin.lead_delete", s.deleteLead)))
	m.HandleFunc("POST /api/admin/crm/leads/{id}/restore", s.admin(s.audited("admin.lead_restore", s.restoreLead)))
	m.HandleFunc("GET /api/admin/ops", s.admin(s.ops))
	m.HandleFunc("GET /api/admin/users", s.admin(s.listUsers))
	m.HandleFunc("GET /api/admin/audit", s.admin(s.listAudit))
	m.HandleFunc("GET /api/admin/metrics", s.metricsEndpoint)
	m.HandleFunc("GET /api/admin/metrics/summary", s.admin(s.metricsSummary))

	m.HandleFunc("GET /api/instances", s.authed(s.listInstances))
	m.HandleFunc("POST /api/instances", s.authed(s.audited("instance.create", s.createInstance)))
	m.HandleFunc("GET /api/instances/{id}", s.authed(s.getInstance))
	m.HandleFunc("PATCH /api/instances/{id}/config", s.authed(s.audited("instance.config", s.configInstance)))
	m.HandleFunc("DELETE /api/instances/{id}", s.authed(s.audited("instance.delete", s.deleteInstance)))
	m.HandleFunc("POST /api/instances/{id}/start", s.authed(s.audited("instance.start", s.startInstance)))
	m.HandleFunc("POST /api/instances/{id}/stop", s.authed(s.audited("instance.stop", s.stopInstance)))
	m.HandleFunc("GET /api/instances/{id}/metrics", s.authed(s.instanceMetrics))
	m.HandleFunc("GET /api/instances/{id}/acl-users", s.authed(s.listACL))
	m.HandleFunc("POST /api/instances/{id}/acl-users", s.authed(s.audited("instance.acl_add", s.addACL)))
	m.HandleFunc("DELETE /api/instances/{id}/acl-users/{username}", s.authed(s.audited("instance.acl_remove", s.deleteACL)))
	m.HandleFunc("GET /api/instances/{id}/keys", s.authed(s.listKeys))
	m.HandleFunc("POST /api/instances/{id}/keys", s.authed(s.audited("instance.key_create", s.addKey)))
	m.HandleFunc("DELETE /api/instances/{id}/keys/{kid}", s.authed(s.audited("instance.key_revoke", s.deleteKey)))

	m.HandleFunc("POST /api/nodes/heartbeat", s.heartbeat)
	m.HandleFunc("GET /api/nodes/desired", s.desired)
	m.HandleFunc("POST /api/nodes/report", s.report)
	m.HandleFunc("POST /api/nodes/snapshots/{sid}", s.reportSnapshot)
	m.HandleFunc("GET /api/instances/{id}/connect", s.authed(s.connectInfo))
	m.HandleFunc("GET /api/memory/banks", s.authed(s.listBanks))
	m.HandleFunc("POST /api/memory/banks", s.authed(s.audited("memory.bank_create", s.createBank)))
	m.HandleFunc("GET /api/memory/mcp-tools", s.authed(s.mcpTools))
	m.HandleFunc("POST /api/memory/rotate-key", s.authed(s.audited("memory.rotate_key", s.rotateMemoryKeys)))
	m.HandleFunc("POST /api/mcp", s.authed(s.mcpRPC))
	m.HandleFunc("GET /api/snapshots", s.authed(s.listProjectSnapshots))
	m.HandleFunc("PUT /api/snapshots/{project}", s.authed(s.audited("snapshot.put", s.putProjectSnapshot)))
	m.HandleFunc("GET /api/snapshots/{project}", s.authed(s.getProjectSnapshot))
	m.HandleFunc("DELETE /api/snapshots/{project}", s.authed(s.audited("snapshot.delete", s.deleteProjectSnapshot)))
	m.HandleFunc("POST /api/snapshots/{project}/invalidate", s.authed(s.audited("snapshot.invalidate", s.invalidateProjectSnapshot)))
	m.HandleFunc("POST /api/webhooks/snapshots/invalidate", s.snapshotWebhookInvalidate)
	m.HandleFunc("PATCH /api/memory/banks/{bank}", s.authed(s.audited("memory.bank_update", s.patchBank)))
	m.HandleFunc("DELETE /api/memory/banks/{bank}", s.authed(s.audited("memory.bank_delete", s.deleteBank)))
	m.HandleFunc("POST /api/memory/banks/{bank}/memories", s.authed(s.remember))
	m.HandleFunc("GET /api/memory/banks/{bank}/memories", s.authed(s.recall))
	m.HandleFunc("GET /api/memory/banks/{bank}/memories/{mid}", s.authed(s.getMemory))
	m.HandleFunc("DELETE /api/memory/banks/{bank}/memories/{mid}", s.authed(s.audited("memory.forget", s.forget)))
	m.HandleFunc("GET /api/memory/banks/{bank}/brief", s.authed(s.brief))
	m.HandleFunc("GET /api/memory/banks/{bank}/reflect", s.authed(s.reflect))
	m.HandleFunc("POST /api/memory/banks/{bank}/sweep", s.authed(s.sweepMemories))
	s.registerBuildCacheRoutes(m)
	m.HandleFunc("GET /api/memory/banks/{bank}/export", s.authed(s.audited("memory.export", s.exportMemories)))
	m.HandleFunc("POST /api/memory/banks/{bank}/import", s.authed(s.audited("memory.import", s.importMemories)))
	m.HandleFunc("POST /api/memory/banks/{bank}/artifacts", s.authed(s.putArtifact))
	m.HandleFunc("GET /api/memory/banks/{bank}/artifacts", s.authed(s.listArtifacts))
	m.HandleFunc("GET /api/memory/banks/{bank}/artifacts/{hash}", s.authed(s.getArtifact))
	m.HandleFunc("DELETE /api/memory/banks/{bank}/artifacts/{hash}", s.authed(s.audited("memory.artifact_delete", s.deleteArtifact)))
	m.HandleFunc("POST /api/memory/banks/{bank}/checkpoints", s.authed(s.saveCheckpoint))
	m.HandleFunc("GET /api/memory/banks/{bank}/checkpoints", s.authed(s.listCheckpoints))
	m.HandleFunc("POST /api/memory/banks/{bank}/checkpoints/{cid}/restore", s.authed(s.audited("memory.restore", s.restoreCheckpoint)))
	m.HandleFunc("GET /api/memory/banks/{bank}/locks", s.authed(s.listLocks))
	m.HandleFunc("POST /api/memory/banks/{bank}/locks/{name}", s.authed(s.acquireLock))
	m.HandleFunc("DELETE /api/memory/banks/{bank}/locks/{name}", s.authed(s.releaseLock))
	m.HandleFunc("POST /api/memory/banks/{bank}/eval", s.authed(s.evaluate))
	m.HandleFunc("GET /api/instances/{id}/snapshots", s.authed(s.listSnapshots))
	m.HandleFunc("POST /api/instances/{id}/snapshots", s.authed(s.audited("instance.snapshot", s.requestSnapshot)))

	m.HandleFunc("POST /api/instances/{id}/compat", s.authed(s.compatCheck))
	m.HandleFunc("POST /api/instances/{id}/migrate", s.authed(s.audited("instance.migrate", s.migrateInto)))
	m.HandleFunc("GET /api/instances/{id}/data/keys", s.authed(s.dataKeys))
	m.HandleFunc("GET /api/instances/{id}/data/key", s.authed(s.dataKey))
	m.HandleFunc("PUT /api/instances/{id}/data/key", s.authed(s.audited("instance.data_set", s.putDataKey)))
	m.HandleFunc("DELETE /api/instances/{id}/data/key", s.authed(s.audited("instance.data_delete", s.deleteDataKey)))
	m.HandleFunc("GET /api/monitoring/overview", s.authed(s.monitoringOverview))
	m.HandleFunc("GET /api/monitoring/grafana-dashboard", s.authed(s.grafanaDashboard))
	m.HandleFunc("GET /api/monitoring/hypervisors", s.authed(s.listHypervisors))
	m.HandleFunc("POST /api/monitoring/hypervisors", s.authed(s.audited("hypervisor.create", s.createHypervisor)))
	m.HandleFunc("DELETE /api/monitoring/hypervisors/{id}", s.authed(s.audited("hypervisor.delete", s.deleteHypervisor)))
	m.HandleFunc("POST /api/monitoring/hypervisors/{id}/test", s.authed(s.testHypervisor))
	m.HandleFunc("GET /api/monitoring/hypervisors/status", s.authed(s.hypervisorStatus))
	m.HandleFunc("GET /api/admin/hypervisors", s.admin(s.adminHypervisors))
	m.HandleFunc("POST /api/billing/coupon/preview", s.authed(s.couponPreview))

	m.HandleFunc("/", s.web)
	return s.recoverer(s.instrument(s.headers(gzipStatic(versionAlias(s.rateLimitAPI(s.idempotency(m)))))))
}

// ---- middleware ----

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				s.Log.Error("panic", "err", fmt.Sprint(v), "stack", string(debug.Stack()))
				writeErr(w, http.StatusInternalServerError, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) isTLS(r *http.Request) bool {
	return r.TLS != nil || (s.Cfg.TrustProxy && r.Header.Get("X-Forwarded-Proto") == "https")
}

func (s *Server) headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if s.isTLS(r) {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		next.ServeHTTP(w, r)
	})
}

type limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	hits   map[string][]time.Time
}

func newLimiter(max int, window time.Duration) *limiter {
	return &limiter{max: max, window: window, hits: map[string][]time.Time{}}
}

func (l *limiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	keep := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if now.Sub(t) < l.window {
			keep = append(keep, t)
		}
	}
	if len(keep) >= l.max {
		l.hits[key] = keep
		return false
	}
	l.hits[key] = append(keep, now)
	if len(l.hits) > 10000 {
		l.hits = map[string][]time.Time{}
	}
	return true
}

// SetRateLimit changes the auth/contact rate limit (tests).
func (s *Server) SetRateLimit(max int, window time.Duration) { s.limiter = newLimiter(max, window) }

func (s *Server) limit(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.limiter.allow(r.URL.Path + "|" + s.clientIP(r)) {
			w.Header().Set("Retry-After", "60")
			writeErr(w, http.StatusTooManyRequests, "too many requests")
			return
		}
		h(w, r)
	}
}

func (s *Server) clientIP(r *http.Request) string {
	if s.Cfg.TrustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			ip := strings.TrimSpace(strings.Split(xff, ",")[0])
			if net.ParseIP(ip) != nil {
				return ip
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// ---- auth context ----

type ctxKey struct{}

type principal struct {
	User *store.User
	Via  string // "session", "token" or "oauth"
	CSRF string // session CSRF token (empty for bearer tokens)

	Scopes  []string // nil for sessions (full rights)
	Kind    string   // user | admin_global | admin_fine | oauth
	TokenID string
}

func userFrom(r *http.Request) *store.User { return r.Context().Value(ctxKey{}).(*principal).User }

func (s *Server) resolve(r *http.Request) (*principal, string, error) {
	if h := r.Header.Get("Authorization"); h != "" {
		tok, ok := strings.CutPrefix(h, "Bearer ")
		switch {
		case ok && strings.HasPrefix(tok, oauthAccessPrefix):
			gid, scopes, u, err := s.DB.GrantUser(r.Context(), auth.Hash(tok))
			if err != nil {
				return nil, "", err
			}
			return &principal{User: u, Via: "oauth", Scopes: store.SplitScopes(scopes), Kind: "oauth", TokenID: gid}, "", nil
		case ok && (strings.HasPrefix(tok, tokenPrefix) || strings.HasPrefix(tok, adminTokenPrefix)):
			t, u, err := s.DB.TokenRecord(r.Context(), auth.Hash(tok))
			if err != nil {
				return nil, "", err
			}
			if t.Kind != "user" && !IsAdmin(u) {
				return nil, "", store.ErrNotFound
			}
			return &principal{User: u, Via: "token", Scopes: t.Scopes, Kind: t.Kind, TokenID: t.ID}, "", nil
		}
		return nil, "", store.ErrNotFound
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil, "", store.ErrNotFound
	}
	u, csrf, err := s.DB.SessionUser(r.Context(), auth.Hash(c.Value))
	if err != nil {
		return nil, "", err
	}
	return &principal{User: u, Via: "session"}, csrf, nil
}

func (s *Server) authed(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, csrf, err := s.resolve(r)
		if err != nil || p.User.Disabled {
			writeErr(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if p.Via == "session" && r.Method != http.MethodGet && r.Method != http.MethodHead {
			if got := r.Header.Get("X-CSRF-Token"); got == "" || !auth.Equal(got, csrf) {
				writeErr(w, http.StatusForbidden, "missing or invalid CSRF token")
				return
			}
		}
		if !s.checkScope(w, r, p) {
			return
		}
		p.CSRF = csrf
		h(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, p)))
	}
}

// IsAdmin: admin role, verified email, and never the reserved address.
func IsAdmin(u *store.User) bool {
	return u != nil && u.Role == "admin" && u.EmailVerified && !u.Disabled &&
		config.NormalizeEmail(u.Email) != config.ForbiddenAdminEmail
}

func (s *Server) admin(h http.HandlerFunc) http.HandlerFunc {
	return s.authed(func(w http.ResponseWriter, r *http.Request) {
		if !IsAdmin(userFrom(r)) {
			writeErr(w, http.StatusForbidden, "admin only")
			return
		}
		h(w, r)
	})
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

// storeErr maps store errors to HTTP responses without leaking details.
func (s *Server) storeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "not found")
	case errors.Is(err, store.ErrConflict):
		writeErr(w, http.StatusConflict, "already exists")
	case errors.Is(err, store.ErrCouponExhausted):
		writeErr(w, http.StatusConflict, "coupon is disabled or used up")
	case errors.Is(err, store.ErrBuiltin):
		writeErr(w, http.StatusConflict, "built-in coupons can be disabled but not deleted")
	default:
		s.Log.Error("store", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
	}
}

var emailRe = regexp.MustCompile(`^[^@\s]{1,64}@[^@\s]{1,255}\.[^@\s]{2,}$`)

func validEmail(e string) bool { return len(e) <= 254 && emailRe.MatchString(e) }
