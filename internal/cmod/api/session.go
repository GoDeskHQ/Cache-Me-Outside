package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
)

// session answers 200 for everyone so the web app can learn whether it is
// signed in without an error in the browser console. Signed in, it returns
// the same body as GET /api/account plus "authenticated": true; signed out,
// {"authenticated": false, "user": null}. GET /api/account still answers
// 401 to anonymous API clients.
func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p, csrf, err := s.resolve(r)
	if err != nil || p == nil || p.User == nil || p.User.Disabled {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false, "user": nil})
		return
	}
	p.CSRF = csrf
	cw := &captureWriter{header: http.Header{}}
	s.me(cw, r.WithContext(context.WithValue(r.Context(), ctxKey{}, p)))
	body := map[string]any{}
	if cw.code >= 400 || json.Unmarshal(cw.buf.Bytes(), &body) != nil {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false, "user": nil})
		return
	}
	body["authenticated"] = true
	writeJSON(w, http.StatusOK, body)
}

type captureWriter struct {
	header http.Header
	buf    bytes.Buffer
	code   int
}

func (c *captureWriter) Header() http.Header         { return c.header }
func (c *captureWriter) Write(b []byte) (int, error) { return c.buf.Write(b) }
func (c *captureWriter) WriteHeader(code int)        { c.code = code }
