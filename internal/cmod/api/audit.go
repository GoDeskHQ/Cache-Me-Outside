package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/config"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

// record writes an audit entry; failures are logged, never shown to the user.
func (s *Server) record(r *http.Request, u *store.User, email, action, target, result string, detail map[string]any) {
	e := store.AuditEntry{Action: action, Target: target, Result: result, IP: s.clientIP(r)}
	if u != nil {
		e.ActorID, e.ActorEmail = u.ID, u.Email
	} else {
		e.ActorEmail = config.NormalizeEmail(email)
	}
	if len(detail) > 0 {
		if b, err := json.Marshal(detail); err == nil {
			e.Detail = string(b)
		}
	}
	if err := s.DB.Audit(r.Context(), e); err != nil {
		s.Log.Error("audit write failed", "action", action, "err", err)
		return
	}
	s.metrics().audit(action)
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(c int) {
	if w.code == 0 {
		w.code = c
	}
	w.ResponseWriter.WriteHeader(c)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// audited records an authenticated action with its outcome. It sits inside
// authed/admin, so the actor is always known. Targets come from path values.
func (s *Server) audited(action string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sw := &statusWriter{ResponseWriter: w}
		h(sw, r)
		if sw.code == 0 {
			sw.code = http.StatusOK
		}
		var target []string
		for _, k := range []string{"id", "code", "username", "kid"} {
			if v := r.PathValue(k); v != "" {
				target = append(target, k+"="+v)
			}
		}
		result := "ok"
		if sw.code >= 400 {
			result = "failed"
		}
		var u *store.User
		if p, ok := r.Context().Value(ctxKey{}).(*principal); ok {
			u = p.User
		}
		s.record(r, u, "", action, strings.Join(target, " "), result, map[string]any{"status": sw.code, "method": r.Method})
	}
}

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	es, err := s.DB.ListAudit(r.Context(), store.AuditFilter{Action: q.Get("action"), Actor: config.NormalizeEmail(q.Get("actor")), Before: before, Limit: limit})
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": es})
}

// myActivity lists the signed-in user's own audit events. It is scoped by the
// session user on the server; no query parameter can widen it, and IP and
// free-form detail are not returned.
func (s *Server) myActivity(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	es, err := s.DB.ListAudit(r.Context(), store.AuditFilter{Owner: u, Action: q.Get("action"), Before: before, Limit: limit})
	if err != nil {
		s.storeErr(w, err)
		return
	}
	type entry struct {
		ID     string `json:"id"`
		At     int64  `json:"at"`
		Action string `json:"action"`
		Target string `json:"target,omitempty"`
		Result string `json:"result"`
	}
	out := make([]entry, 0, len(es))
	for _, e := range es {
		out = append(out, entry{e.ID, e.At, e.Action, e.Target, e.Result})
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": out})
}
