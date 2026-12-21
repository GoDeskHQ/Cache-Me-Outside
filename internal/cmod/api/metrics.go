package api

import (
	"fmt"
	"net/http"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/auth"
)

// Prometheus text exposition for cmod. Labels are bounded: route patterns
// come from the mux (never raw paths), so cardinality stays fixed.

type reqKey struct{ method, route, code string }

type metricSet struct {
	mu      sync.Mutex
	started time.Time
	reqs    map[reqKey]uint64
	durSum  map[string]float64
	durN    map[string]uint64
	audits  map[string]uint64
}

var (
	metricsMu  sync.Mutex
	metricsFor = map[*Server]*metricSet{}
)

func (s *Server) metrics() *metricSet {
	metricsMu.Lock()
	defer metricsMu.Unlock()
	m := metricsFor[s]
	if m == nil {
		m = &metricSet{started: time.Now(), reqs: map[reqKey]uint64{}, durSum: map[string]float64{}, durN: map[string]uint64{}, audits: map[string]uint64{}}
		metricsFor[s] = m
	}
	return m
}

func (m *metricSet) audit(action string) {
	m.mu.Lock()
	m.audits[action]++
	m.mu.Unlock()
}

func routeOf(r *http.Request) string {
	p := r.Pattern
	if p == "" {
		return "unmatched"
	}
	if i := strings.IndexByte(p, ' '); i >= 0 {
		p = p[i+1:]
	}
	if p == "/" {
		return "web"
	}
	return p
}

func (s *Server) instrument(next http.Handler) http.Handler {
	m := s.metrics()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		if sw.code == 0 {
			sw.code = http.StatusOK
		}
		route := routeOf(r)
		m.mu.Lock()
		m.reqs[reqKey{r.Method, route, fmt.Sprint(sw.code)}]++
		m.durSum[route] += time.Since(start).Seconds()
		m.durN[route]++
		m.mu.Unlock()
	})
}

func esc(v string) string {
	return strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "\n", "\\n").Replace(v)
}

// metricsEndpoint serves /api/admin/metrics to an admin or to a bearer node
// token (for a Prometheus scraper). It is never public.
func (s *Server) metricsEndpoint(w http.ResponseWriter, r *http.Request) {
	if tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && s.Cfg.NodeToken != "" && auth.Equal(auth.Hash(tok), auth.Hash(s.Cfg.NodeToken)) {
		s.writeMetrics(w, r)
		return
	}
	s.admin(s.writeMetrics)(w, r)
}

func (s *Server) writeMetrics(w http.ResponseWriter, r *http.Request) {
	snap, err := s.DB.Metrics(r.Context(), 5*time.Minute)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	m := s.metrics()
	var b strings.Builder
	g := func(name, help, typ string) { fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ) }
	g("cmo_build_info", "cmod build information.", "gauge")
	fmt.Fprintf(&b, "cmo_build_info{version=\"%s\",go=\"%s\"} 1\n", esc(s.Cfg.ReleaseVersion), runtime.Version())
	g("cmo_uptime_seconds", "Seconds since cmod started.", "gauge")
	fmt.Fprintf(&b, "cmo_uptime_seconds %.0f\n", time.Since(m.started).Seconds())
	g("cmo_users", "Registered accounts.", "gauge")
	fmt.Fprintf(&b, "cmo_users %d\n", snap.Users)
	g("cmo_admins", "Accounts with the admin role.", "gauge")
	fmt.Fprintf(&b, "cmo_admins %d\n", snap.Admins)
	g("cmo_instances", "Instances by desired status.", "gauge")
	statuses := make([]string, 0, len(snap.Instances))
	for k := range snap.Instances {
		statuses = append(statuses, k)
	}
	sort.Strings(statuses)
	for _, k := range statuses {
		fmt.Fprintf(&b, "cmo_instances{status=\"%s\"} %d\n", esc(k), snap.Instances[k])
	}
	g("cmo_instances_reporting", "Instances with agent data newer than five minutes.", "gauge")
	fmt.Fprintf(&b, "cmo_instances_reporting %d\n", snap.FreshObserved)
	g("cmo_audit_log_entries", "Rows in the audit log.", "gauge")
	fmt.Fprintf(&b, "cmo_audit_log_entries %d\n", snap.AuditEvents)
	g("cmo_goroutines", "Goroutines in the cmod process.", "gauge")
	fmt.Fprintf(&b, "cmo_goroutines %d\n", runtime.NumGoroutine())

	m.mu.Lock()
	keys := make([]reqKey, 0, len(m.reqs))
	for k := range m.reqs {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, c := keys[i], keys[j]
		return a.route+a.method+a.code < c.route+c.method+c.code
	})
	g("cmo_http_requests_total", "HTTP requests by method, route pattern and status.", "counter")
	for _, k := range keys {
		fmt.Fprintf(&b, "cmo_http_requests_total{method=\"%s\",route=\"%s\",code=\"%s\"} %d\n", esc(k.method), esc(k.route), k.code, m.reqs[k])
	}
	routes := make([]string, 0, len(m.durN))
	for k := range m.durN {
		routes = append(routes, k)
	}
	sort.Strings(routes)
	g("cmo_http_request_duration_seconds", "HTTP request latency by route pattern.", "summary")
	for _, k := range routes {
		fmt.Fprintf(&b, "cmo_http_request_duration_seconds_sum{route=\"%s\"} %.6f\n", esc(k), m.durSum[k])
		fmt.Fprintf(&b, "cmo_http_request_duration_seconds_count{route=\"%s\"} %d\n", esc(k), m.durN[k])
	}
	actions := make([]string, 0, len(m.audits))
	for k := range m.audits {
		actions = append(actions, k)
	}
	sort.Strings(actions)
	g("cmo_audit_events_total", "Audit events recorded since start, by action.", "counter")
	for _, k := range actions {
		fmt.Fprintf(&b, "cmo_audit_events_total{action=\"%s\"} %d\n", esc(k), m.audits[k])
	}
	m.mu.Unlock()
	s.writeBuildCacheMetrics(r.Context(), &b)
	s.writeSidekarMetrics(&b, r.Context())
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = w.Write([]byte(b.String()))
}
