package api

import (
	"compress/gzip"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
)

// compressible lists the static file types worth gzip (already-compressed
// formats such as woff2, png and ico are sent as they are).
var compressible = map[string]bool{
	".html": true, ".css": true, ".js": true, ".mjs": true, ".json": true, ".webmanifest": true,
	".svg": true, ".txt": true, ".xml": true, ".map": true,
}

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		if q, ok := strings.CutPrefix(strings.TrimSpace(params), "q="); ok {
			if v, err := strconv.ParseFloat(q, 64); err == nil && v == 0 {
				return false
			}
		}
		return true
	}
	return false
}

func addVaryAcceptEncoding(h http.Header) {
	for _, v := range h.Values("Vary") {
		for _, f := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(f), "Accept-Encoding") {
				return
			}
		}
	}
	h.Add("Vary", "Accept-Encoding")
}

// gzipResponseWriter compresses a text response when the client accepts gzip.
// The decision is made when the status and headers are final, so non-2xx
// responses, range responses and already-encoded bodies pass through.
type gzipResponseWriter struct {
	http.ResponseWriter
	req         *http.Request
	gz          *gzip.Writer
	wroteHeader bool
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		g.ResponseWriter.WriteHeader(code)
		return
	}
	g.wroteHeader = true
	h := g.Header()
	ct := h.Get("Content-Type")
	mt, _, _ := mime.ParseMediaType(ct)
	ext := strings.ToLower(path.Ext(g.req.URL.Path))
	isText := strings.HasPrefix(mt, "text/") || mt == "application/javascript" || mt == "application/json" ||
		mt == "application/manifest+json" || mt == "image/svg+xml" || mt == "application/xml" ||
		(mt == "" && compressible[ext])
	if g.req.Method != http.MethodHead && code >= 200 && code < 300 && code != http.StatusNoContent &&
		h.Get("Content-Encoding") == "" && h.Get("Content-Range") == "" && isText && acceptsGzip(g.req) {
		h.Del("Content-Length")
		h.Del("Accept-Ranges")
		h.Set("Content-Encoding", "gzip")
		addVaryAcceptEncoding(h)
		g.gz = gzip.NewWriter(g.ResponseWriter)
	} else if isText {
		addVaryAcceptEncoding(h)
	}
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipResponseWriter) Write(b []byte) (int, error) {
	if !g.wroteHeader {
		if g.Header().Get("Content-Type") == "" {
			g.Header().Set("Content-Type", http.DetectContentType(b))
		}
		g.WriteHeader(http.StatusOK)
	}
	if g.gz != nil {
		return g.gz.Write(b)
	}
	return g.ResponseWriter.Write(b)
}

func (g *gzipResponseWriter) close() {
	if g.gz != nil {
		_ = g.gz.Close()
	}
}

func (g *gzipResponseWriter) Unwrap() http.ResponseWriter { return g.ResponseWriter }

// gzipStatic compresses the web app's HTML, CSS, JS, SVG and text files.
// API and metrics responses are left alone.
func gzipStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasPrefix(p, "/api/") || p == "/api" || strings.HasPrefix(p, "/.well-known/") {
			next.ServeHTTP(w, r)
			return
		}
		ext := strings.ToLower(path.Ext(p))
		if ext != "" && !compressible[ext] {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipResponseWriter{ResponseWriter: w, req: r}
		next.ServeHTTP(gw, r)
		gw.close()
	})
}
