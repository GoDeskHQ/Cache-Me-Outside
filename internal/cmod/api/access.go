package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/auth"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

// Dual-tier API tokens, OAuth 2.0 / plugin Authorize (authorization code +
// PKCE), /api/v1 versioning, per-credential rate limits and Idempotency-Key
// support. GoDesk API-First standard, including the 2026-12-27 additions.

const (
	adminTokenPrefix  = "cmo_adm_"
	oauthAccessPrefix = "cmo_oat_"
	oauthRefreshPref  = "cmo_ort_"
	oauthCodePrefix   = "cmo_oac_"
	oauthCodeTTL      = 300
	oauthAccessTTL    = 3600
)

var userScopes = map[string]string{
	"account:read":    "Read your profile and account activity",
	"instances:read":  "View your cache instances, metrics and keys",
	"instances:write": "Create, change, start, stop and delete your cache instances",
	"memory:read":     "Read your agent memory banks",
	"memory:write":    "Write to your agent memory banks and snapshots",
	"monitoring:read": "View monitoring for your instances",
	"billing:read":    "View your subscriptions",
	"tokens:manage":   "Create and revoke your API tokens and connected apps",
}

var adminScopes = map[string]string{
	"admin:ops:read":      "View platform operations and metrics",
	"admin:users:read":    "List platform users",
	"admin:audit:read":    "Read the audit log",
	"admin:crm:read":      "View CRM leads and the heatmap",
	"admin:crm:write":     "Update or delete CRM leads",
	"admin:coupons:read":  "View coupons",
	"admin:coupons:write": "Create, change or delete coupons",
	"admin:tokens:manage": "Manage admin dashboard API tokens",
}

func principalFrom(r *http.Request) *principal {
	p, _ := r.Context().Value(ctxKey{}).(*principal)
	return p
}

func hasScope(scopes []string, need string) bool {
	for _, s := range scopes {
		if s == "*" || s == need {
			return true
		}
		if s == "admin:*" && strings.HasPrefix(need, "admin:") {
			return true
		}
		if strings.HasSuffix(s, ":*") && strings.HasPrefix(need, strings.TrimSuffix(s, "*")) {
			return true
		}
		// A write scope includes the matching read scope.
		if strings.HasSuffix(need, ":read") && s == strings.TrimSuffix(need, ":read")+":write" {
			return true
		}
	}
	return false
}

func isRead(m string) bool { return m == http.MethodGet || m == http.MethodHead }

// requiredScope maps a request to the scope a scoped credential needs.
func requiredScope(r *http.Request) string {
	p := r.URL.Path
	rw := func(base string) string {
		if isRead(r.Method) {
			return base + ":read"
		}
		return base + ":write"
	}
	switch {
	case strings.HasPrefix(p, "/api/admin/tokens"):
		return "admin:tokens:manage"
	case strings.HasPrefix(p, "/api/admin/coupons"):
		return rw("admin:coupons")
	case strings.HasPrefix(p, "/api/admin/crm"), strings.HasPrefix(p, "/api/admin/heatmap"):
		return rw("admin:crm")
	case strings.HasPrefix(p, "/api/admin/audit"):
		return "admin:audit:read"
	case strings.HasPrefix(p, "/api/admin/users"):
		return "admin:users:read"
	case strings.HasPrefix(p, "/api/admin/"):
		return "admin:ops:read"
	case strings.HasPrefix(p, "/api/account/tokens"), strings.HasPrefix(p, "/api/account/connected-apps"), strings.HasPrefix(p, "/api/account/oauth-clients"):
		return "tokens:manage"
	case strings.HasPrefix(p, "/api/memory"), strings.HasPrefix(p, "/api/snapshots"), p == "/api/mcp":
		return rw("memory")
	case strings.HasPrefix(p, "/api/instances"):
		return rw("instances")
	case strings.HasPrefix(p, "/api/monitoring"):
		if isRead(r.Method) {
			return "monitoring:read"
		}
		return "instances:write"
	case strings.HasPrefix(p, "/api/billing"), strings.HasPrefix(p, "/api/user/subscriptions"):
		if isRead(r.Method) {
			return "billing:read"
		}
		return "account:read"
	}
	return "account:read"
}

// checkScope enforces scopes for bearer credentials. Browser sessions keep
// full rights. A token may always revoke itself (CLI logout).
func (s *Server) checkScope(w http.ResponseWriter, r *http.Request, p *principal) bool {
	if p.Via == "session" || p.Scopes == nil {
		return true
	}
	need := requiredScope(r)
	if need == "tokens:manage" && r.Method == http.MethodDelete && p.TokenID != "" && r.PathValue("id") == p.TokenID {
		return true
	}
	if strings.HasPrefix(need, "admin:") {
		if p.Kind == "user" && !(hasScope(p.Scopes, "*") && IsAdmin(p.User)) {
			writeErr(w, http.StatusForbidden, "token scope does not allow this action")
			return false
		}
		if p.Kind == "oauth" && !IsAdmin(p.User) {
			writeErr(w, http.StatusForbidden, "admin only")
			return false
		}
	}
	if hasScope(p.Scopes, need) || (hasScope(p.Scopes, "*") && p.Kind != "admin_fine") {
		return true
	}
	writeErr(w, http.StatusForbidden, "token scope does not allow this action")
	return false
}

// ---- per-credential rate limit ----

type rateWindow struct {
	start time.Time
	n     int
}

type apiRate struct {
	mu    sync.Mutex
	limit int
	m     map[string]*rateWindow
}

var apiLimiter = &apiRate{limit: 600, m: map[string]*rateWindow{}}

func clientIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func (l *apiRate) allow(key string) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if len(l.m) > 50000 {
		l.m = map[string]*rateWindow{}
	}
	w := l.m[key]
	if w == nil || now.Sub(w.start) >= time.Minute {
		l.m[key] = &rateWindow{start: now, n: 1}
		return true, l.limit - 1
	}
	w.n++
	if w.n > l.limit {
		return false, int(time.Until(w.start.Add(time.Minute)).Seconds()) + 1
	}
	return true, l.limit - w.n
}

func (s *Server) rateLimitAPI(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if !(strings.HasPrefix(p, "/api/") || p == "/oauth/token") {
			next.ServeHTTP(w, r)
			return
		}
		key := "ip:" + clientIP(r)
		if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
			key = "tok:" + auth.Hash(h)
		} else if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
			key = "ses:" + auth.Hash(c.Value)
		}
		ok, v := apiLimiter.allow(key)
		w.Header().Set("RateLimit-Limit", strconv.Itoa(apiLimiter.limit))
		if !ok {
			w.Header().Set("Retry-After", strconv.Itoa(v))
			w.Header().Set("RateLimit-Remaining", "0")
			writeErr(w, http.StatusTooManyRequests, "rate limit exceeded")
			return
		}
		w.Header().Set("RateLimit-Remaining", strconv.Itoa(v))
		next.ServeHTTP(w, r)
	})
}

// versionAlias rewrites /api/v1/... onto the same handlers as /api/....
func versionAlias(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rest, ok := strings.CutPrefix(r.URL.Path, "/api/v1/"); ok {
			r2 := r.Clone(r.Context())
			u := *r.URL
			u.Path = "/api/" + rest
			r2.URL = &u
			r = r2
		}
		next.ServeHTTP(w, r)
	})
}

// ---- Idempotency-Key ----

type idemWriter struct {
	http.ResponseWriter
	code int
	buf  bytes.Buffer
}

func (w *idemWriter) WriteHeader(c int) {
	if w.code == 0 {
		w.code = c
	}
	w.ResponseWriter.WriteHeader(c)
}
func (w *idemWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = 200
	}
	w.buf.Write(b)
	return w.ResponseWriter.Write(b)
}

func (s *Server) idempotency(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		if key == "" || r.Method != http.MethodPost || !strings.HasPrefix(r.URL.Path, "/api/") || len(key) > 255 {
			next.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
		if err != nil {
			writeErr(w, http.StatusBadRequest, "could not read body")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		actor := "ip:" + clientIP(r)
		if h := r.Header.Get("Authorization"); h != "" {
			actor = "tok:" + auth.Hash(h)
		} else if c, err := r.Cookie(sessionCookie); err == nil {
			actor = "ses:" + auth.Hash(c.Value)
		}
		sum := sha256.Sum256(body)
		reqHash := base64.RawURLEncoding.EncodeToString(sum[:])
		if rec, err := s.DB.IdemGet(r.Context(), actor, key); err == nil {
			if rec.Method != r.Method || rec.Path != r.URL.Path || rec.ReqHash != reqHash {
				writeErr(w, http.StatusConflict, "Idempotency-Key was already used with a different request")
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Idempotency-Replayed", "true")
			w.WriteHeader(rec.Status)
			_, _ = w.Write([]byte(rec.Body))
			return
		}
		iw := &idemWriter{ResponseWriter: w}
		next.ServeHTTP(iw, r)
		if iw.code >= 200 && iw.code < 500 && iw.code != http.StatusTooManyRequests && iw.code != http.StatusUnauthorized {
			_ = s.DB.IdemPut(r.Context(), actor, key, store.IdemRecord{Method: r.Method, Path: r.URL.Path, ReqHash: reqHash, Status: iw.code, Body: iw.buf.String()})
		}
	})
}

// ---- scope validation ----

func normalizeScopes(in []string, admin bool) ([]string, error) {
	if len(in) == 0 {
		return []string{"*"}, nil
	}
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		_, u := userScopes[s]
		_, a := adminScopes[s]
		switch {
		case s == "*":
		case u:
		case admin && (a || s == "admin:*"):
		default:
			return nil, errors.New("unknown scope: " + s)
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		return []string{"*"}, nil
	}
	return out, nil
}

func prefixOf(tok string) string {
	if len(tok) > 14 {
		return tok[:14]
	}
	return tok
}

func sessionOnly(w http.ResponseWriter, r *http.Request) bool {
	p := principalFrom(r)
	if p == nil || p.Via != "session" {
		writeErr(w, http.StatusForbidden, "sign in with your browser session to manage credentials")
		return false
	}
	return true
}

// ---- user account tokens (scoped) ----

func (s *Server) listUserTokens(w http.ResponseWriter, r *http.Request) {
	ts, err := s.DB.ListScopedTokens(r.Context(), userFrom(r).ID)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pageTokens(r, ts))
}

func pageTokens(r *http.Request, ts []store.ScopedToken) map[string]any {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}
	if offset > len(ts) {
		offset = len(ts)
	}
	end := offset + limit
	if end > len(ts) {
		end = len(ts)
	}
	out := map[string]any{"tokens": ts[offset:end], "limit": limit, "offset": offset, "total": len(ts)}
	if end < len(ts) {
		out["next_offset"] = end
	}
	return out
}

func (s *Server) createUserToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name    string   `json:"name"`
		TTLDays int      `json:"ttl_days"`
		Scopes  []string `json:"scopes"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.TTLDays == 0 {
		in.TTLDays = 90
	}
	if in.Name == "" || len(in.Name) > 64 || in.TTLDays < 1 || in.TTLDays > 365 {
		writeErr(w, http.StatusBadRequest, "name (1-64 chars) and ttl_days (1-365) required")
		return
	}
	scopes, err := normalizeScopes(in.Scopes, false)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	u := userFrom(r)
	tok, h := auth.NewToken(tokenPrefix)
	t, err := s.DB.CreateAPIToken(r.Context(), u.ID, in.Name, h, time.Now().Add(time.Duration(in.TTLDays)*24*time.Hour).Unix())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	if err := s.DB.SetTokenMeta(r.Context(), t.ID, "user", prefixOf(tok), scopes, u.Email); err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"token": tok, "note": "shown once; store it securely",
		"token_info": map[string]any{"id": t.ID, "name": t.Name, "kind": "user", "prefix": prefixOf(tok), "scopes": scopes, "created_at": t.CreatedAt, "expires_at": t.ExpiresAt},
	})
}

func (s *Server) revokeUserToken(w http.ResponseWriter, r *http.Request) {
	if err := s.DB.RevokeUserToken(r.Context(), userFrom(r).ID, r.PathValue("id")); err != nil {
		s.storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listScopes(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"user_scopes": userScopes}
	if IsAdmin(userFrom(r)) {
		out["admin_scopes"] = adminScopes
	}
	writeJSON(w, http.StatusOK, out)
}

// ---- admin dashboard tokens ----

func (s *Server) listAdminTokens(w http.ResponseWriter, r *http.Request) {
	ts, err := s.DB.ListAdminTokens(r.Context())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pageTokens(r, ts))
}

func (s *Server) createAdminToken(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if p.Via != "session" && p.Kind != "admin_global" {
		writeErr(w, http.StatusForbidden, "admin tokens can be minted from an admin browser session or a global admin token")
		return
	}
	var in struct {
		Name    string   `json:"name"`
		Kind    string   `json:"kind"` // global | fine
		TTLDays int      `json:"ttl_days"`
		Scopes  []string `json:"scopes"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.TTLDays == 0 {
		in.TTLDays = 90
	}
	if in.Name == "" || len(in.Name) > 64 || in.TTLDays < 1 || in.TTLDays > 365 {
		writeErr(w, http.StatusBadRequest, "name (1-64 chars) and ttl_days (1-365) required")
		return
	}
	kind := "admin_fine"
	var scopes []string
	switch in.Kind {
	case "", "fine", "admin_fine":
		if len(in.Scopes) == 0 {
			writeErr(w, http.StatusBadRequest, "fine-grained admin tokens need at least one admin scope")
			return
		}
		var err error
		scopes, err = normalizeScopes(in.Scopes, true)
		if err != nil || hasScope(scopes, "*") && len(scopes) == 1 && scopes[0] == "*" {
			writeErr(w, http.StatusBadRequest, "invalid fine-grained scopes")
			return
		}
		for _, sc := range scopes {
			if !strings.HasPrefix(sc, "admin:") {
				writeErr(w, http.StatusBadRequest, "fine-grained admin tokens take admin:* scopes only")
				return
			}
		}
	case "global", "admin_global":
		kind = "admin_global"
		scopes = []string{"*"}
	default:
		writeErr(w, http.StatusBadRequest, "kind must be global or fine")
		return
	}
	u := userFrom(r)
	tok, h := auth.NewToken(adminTokenPrefix)
	t, err := s.DB.CreateAPIToken(r.Context(), u.ID, in.Name, h, time.Now().Add(time.Duration(in.TTLDays)*24*time.Hour).Unix())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	if err := s.DB.SetTokenMeta(r.Context(), t.ID, kind, prefixOf(tok), scopes, u.Email); err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"token": tok, "note": "shown once; store it securely",
		"token_info": map[string]any{"id": t.ID, "name": t.Name, "kind": kind, "prefix": prefixOf(tok), "scopes": scopes, "created_by": u.Email, "created_at": t.CreatedAt, "expires_at": t.ExpiresAt},
	})
}

func (s *Server) revokeAdminToken(w http.ResponseWriter, r *http.Request) {
	if err := s.DB.RevokeAdminToken(r.Context(), r.PathValue("id")); err != nil {
		s.storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- OAuth clients (apps) ----

func validRedirect(u string) bool {
	p, err := url.Parse(u)
	if err != nil || p.Fragment != "" || p.Host == "" {
		return false
	}
	if p.Scheme == "https" {
		return true
	}
	host := p.Hostname()
	return p.Scheme == "http" && (host == "localhost" || host == "127.0.0.1" || host == "::1")
}

func (s *Server) listOAuthClients(w http.ResponseWriter, r *http.Request) {
	cs, err := s.DB.ListOAuthClients(r.Context(), userFrom(r).ID)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"clients": cs})
}

func (s *Server) createOAuthClient(w http.ResponseWriter, r *http.Request) {
	if !sessionOnly(w, r) {
		return
	}
	var in struct {
		Name         string   `json:"name"`
		RedirectURIs []string `json:"redirect_uris"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 64 || len(in.RedirectURIs) == 0 || len(in.RedirectURIs) > 10 {
		writeErr(w, http.StatusBadRequest, "name (1-64 chars) and 1-10 redirect_uris required")
		return
	}
	for _, u := range in.RedirectURIs {
		if !validRedirect(u) {
			writeErr(w, http.StatusBadRequest, "redirect URIs must be https (or http on localhost) with no fragment")
			return
		}
	}
	c, err := s.DB.CreateOAuthClient(r.Context(), userFrom(r).ID, in.Name, in.RedirectURIs)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"client": c})
}

func (s *Server) deleteOAuthClient(w http.ResponseWriter, r *http.Request) {
	if !sessionOnly(w, r) {
		return
	}
	if err := s.DB.DeleteOAuthClient(r.Context(), userFrom(r).ID, r.PathValue("id")); err != nil {
		s.storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listConnectedApps(w http.ResponseWriter, r *http.Request) {
	gs, err := s.DB.ListGrants(r.Context(), userFrom(r).ID)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"connected_apps": gs})
}

func (s *Server) revokeConnectedApp(w http.ResponseWriter, r *http.Request) {
	if err := s.DB.RevokeGrant(r.Context(), userFrom(r).ID, r.PathValue("id")); err != nil {
		s.storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- Authorize ----

type authorizeReq struct {
	ResponseType  string `json:"response_type"`
	ClientID      string `json:"client_id"`
	RedirectURI   string `json:"redirect_uri"`
	Scope         string `json:"scope"`
	State         string `json:"state"`
	CodeChallenge string `json:"code_challenge"`
	Method        string `json:"code_challenge_method"`
	Decision      string `json:"decision"`
}

func authorizeFromQuery(q url.Values) authorizeReq {
	return authorizeReq{ResponseType: q.Get("response_type"), ClientID: q.Get("client_id"), RedirectURI: q.Get("redirect_uri"),
		Scope: q.Get("scope"), State: q.Get("state"), CodeChallenge: q.Get("code_challenge"), Method: q.Get("code_challenge_method")}
}

var challengeRe = func(s string) bool {
	if len(s) < 43 || len(s) > 128 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~') {
			return false
		}
	}
	return true
}

// validateAuthorize checks the client and redirect strictly (never redirect
// on failure) and returns the requested scopes.
func (s *Server) validateAuthorize(r *http.Request, in authorizeReq) (*store.OAuthClient, []string, string) {
	c, err := s.DB.OAuthClient(r.Context(), in.ClientID)
	if err != nil {
		return nil, nil, "unknown client_id"
	}
	ok := false
	for _, u := range c.RedirectURIs {
		if u == in.RedirectURI {
			ok = true
		}
	}
	if !ok {
		return nil, nil, "redirect_uri does not match a registered URI"
	}
	if in.ResponseType != "code" {
		return nil, nil, "response_type must be code"
	}
	if in.Method != "S256" || !challengeRe(in.CodeChallenge) {
		return nil, nil, "PKCE with code_challenge_method=S256 is required"
	}
	var scopes []string
	for _, sc := range strings.Fields(in.Scope) {
		if _, ok := userScopes[sc]; !ok {
			if _, a := adminScopes[sc]; !a {
				return nil, nil, "unknown scope: " + sc
			}
		}
		scopes = append(scopes, sc)
	}
	if len(scopes) == 0 {
		scopes = []string{"account:read"}
	}
	return c, scopes, ""
}

func withParams(redirect string, kv map[string]string) string {
	u, _ := url.Parse(redirect)
	q := u.Query()
	for k, v := range kv {
		if v != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// authorizeInfo feeds the branded consent page. It needs a signed-in browser
// session; signed-out visitors are told to sign in first.
func (s *Server) authorizeInfo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	in := authorizeFromQuery(r.URL.Query())
	c, scopes, problem := s.validateAuthorize(r, in)
	if problem != "" {
		writeErr(w, http.StatusBadRequest, problem)
		return
	}
	p, _, err := s.resolve(r)
	if err != nil || p == nil || p.User == nil || p.Via != "session" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "sign in required", "sign_in": "/login?next=" + url.QueryEscape(r.URL.RequestURI())})
		return
	}
	descs := []map[string]string{}
	for _, sc := range scopes {
		d := userScopes[sc]
		if d == "" {
			d = adminScopes[sc]
		}
		if strings.HasPrefix(sc, "admin:") && !IsAdmin(p.User) {
			continue
		}
		descs = append(descs, map[string]string{"scope": sc, "description": d})
	}
	writeJSON(w, http.StatusOK, map[string]any{"client": map[string]any{"id": c.ID, "name": c.Name}, "redirect_host": hostOf(in.RedirectURI), "scopes": descs, "user": map[string]any{"email": p.User.Email}})
}

func hostOf(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return p.Host
}

// authorizeDecide handles Approve / Deny from the consent page (session + CSRF).
func (s *Server) authorizeDecide(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !sessionOnly(w, r) {
		return
	}
	var in authorizeReq
	if !decode(w, r, &in) {
		return
	}
	c, scopes, problem := s.validateAuthorize(r, in)
	if problem != "" {
		writeErr(w, http.StatusBadRequest, problem)
		return
	}
	u := userFrom(r)
	if in.Decision != "approve" {
		writeJSON(w, http.StatusOK, map[string]any{"redirect": withParams(in.RedirectURI, map[string]string{"error": "access_denied", "state": in.State})})
		return
	}
	kept := scopes[:0]
	for _, sc := range scopes {
		if strings.HasPrefix(sc, "admin:") && !IsAdmin(u) {
			continue
		}
		kept = append(kept, sc)
	}
	if len(kept) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"redirect": withParams(in.RedirectURI, map[string]string{"error": "access_denied", "state": in.State})})
		return
	}
	code, h := auth.NewToken(oauthCodePrefix)
	if err := s.DB.SaveOAuthCode(r.Context(), h, c.ID, u.ID, in.RedirectURI, strings.Join(kept, " "), in.CodeChallenge, oauthCodeTTL); err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"redirect": withParams(in.RedirectURI, map[string]string{"code": code, "state": in.State})})
}

func tokenError(w http.ResponseWriter, code int, e, desc string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, code, map[string]string{"error": e, "error_description": desc})
}

// oauthToken exchanges an authorization code (+ PKCE verifier) or rotates a
// refresh token. Public clients only; PKCE replaces a client secret.
func (s *Server) oauthToken(w http.ResponseWriter, r *http.Request) {
	var f struct{ GrantType, Code, RedirectURI, ClientID, Verifier, Refresh string }
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var in struct {
			GrantType    string `json:"grant_type"`
			Code         string `json:"code"`
			RedirectURI  string `json:"redirect_uri"`
			ClientID     string `json:"client_id"`
			CodeVerifier string `json:"code_verifier"`
			RefreshToken string `json:"refresh_token"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in) != nil {
			tokenError(w, 400, "invalid_request", "invalid JSON body")
			return
		}
		f.GrantType, f.Code, f.RedirectURI, f.ClientID, f.Verifier, f.Refresh = in.GrantType, in.Code, in.RedirectURI, in.ClientID, in.CodeVerifier, in.RefreshToken
	} else {
		if err := r.ParseForm(); err != nil {
			tokenError(w, 400, "invalid_request", "invalid form body")
			return
		}
		f.GrantType, f.Code, f.RedirectURI, f.ClientID, f.Verifier, f.Refresh = r.PostForm.Get("grant_type"), r.PostForm.Get("code"), r.PostForm.Get("redirect_uri"), r.PostForm.Get("client_id"), r.PostForm.Get("code_verifier"), r.PostForm.Get("refresh_token")
	}
	switch f.GrantType {
	case "authorization_code":
		if f.Code == "" || f.Verifier == "" || !challengeRe(f.Verifier) {
			tokenError(w, 400, "invalid_request", "code and code_verifier are required")
			return
		}
		c, err := s.DB.ConsumeOAuthCode(r.Context(), auth.Hash(f.Code))
		if err != nil {
			tokenError(w, 400, "invalid_grant", "code is invalid, expired or already used")
			return
		}
		sum := sha256.Sum256([]byte(f.Verifier))
		if c.ClientID != f.ClientID || c.RedirectURI != f.RedirectURI || base64.RawURLEncoding.EncodeToString(sum[:]) != c.Challenge {
			tokenError(w, 400, "invalid_grant", "client, redirect_uri or PKCE verifier mismatch")
			return
		}
		at, ah := auth.NewToken(oauthAccessPrefix)
		rt, rh := auth.NewToken(oauthRefreshPref)
		id, err := s.DB.CreateGrant(r.Context(), c.ClientID, c.UserID, c.Scopes, ah, rh, oauthAccessTTL)
		if err != nil {
			tokenError(w, 500, "server_error", "could not issue token")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		writeJSON(w, 200, map[string]any{"access_token": at, "refresh_token": rt, "token_type": "Bearer", "expires_in": oauthAccessTTL, "scope": c.Scopes, "grant_id": id})
	case "refresh_token":
		if f.Refresh == "" {
			tokenError(w, 400, "invalid_request", "refresh_token is required")
			return
		}
		id, _, clientID, scopes, err := s.DB.GrantByRefresh(r.Context(), auth.Hash(f.Refresh))
		if err != nil || (f.ClientID != "" && f.ClientID != clientID) {
			tokenError(w, 400, "invalid_grant", "refresh token is invalid or revoked")
			return
		}
		at, ah := auth.NewToken(oauthAccessPrefix)
		rt, rh := auth.NewToken(oauthRefreshPref)
		if err := s.DB.RotateGrant(r.Context(), id, ah, rh, oauthAccessTTL); err != nil {
			tokenError(w, 500, "server_error", "could not refresh token")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"access_token": at, "refresh_token": rt, "token_type": "Bearer", "expires_in": oauthAccessTTL, "scope": scopes, "grant_id": id})
	default:
		tokenError(w, 400, "unsupported_grant_type", "use authorization_code or refresh_token")
	}
}
