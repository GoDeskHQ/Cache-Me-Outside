package api

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/compat"
)

// endpointFor builds the client endpoint for an instance from the deployment
// settings (CMO_INSTANCE_HOST may contain {name} or {id}).
func (s *Server) endpointFor(id, name, user string) compat.Endpoint {
	host := s.Cfg.InstanceHost
	if host == "" {
		if u, err := url.Parse(s.Cfg.PublicURL); err == nil && u.Hostname() != "" {
			host = u.Hostname()
		} else {
			host = "localhost"
		}
	}
	host = strings.NewReplacer("{name}", name, "{id}", id).Replace(host)
	port := s.Cfg.InstancePort
	if port == 0 {
		port = 6379
	}
	return compat.Endpoint{Host: host, Port: port, TLS: s.Cfg.InstanceTLS, Username: user}
}

// connectInfo returns the endpoint, connection string and client snippets.
// It never includes a password: snippets read CMO_PASSWORD.
func (s *Server) connectInfo(w http.ResponseWriter, r *http.Request) {
	i := s.own(w, r)
	if i == nil {
		return
	}
	user := r.URL.Query().Get("user")
	if user == "" {
		if us, err := s.DB.ACLUsers(r.Context(), i.ID); err == nil && len(us) > 0 {
			user = us[0].Username
		}
	}
	if user != "" && user != "default" && !aclUserRe.MatchString(user) {
		writeErr(w, http.StatusBadRequest, "invalid username")
		return
	}
	ep := s.endpointFor(i.ID, i.Name, user)
	snips, err := compat.Snippets(ep, r.URL.Query().Get("client"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"endpoint": ep, "connection_string": ep.URL(), "password_env": compat.PasswordEnv, "snippets": snips})
}

func (s *Server) requestSnapshot(w http.ResponseWriter, r *http.Request) {
	i := s.own(w, r)
	if i == nil {
		return
	}
	sn, err := s.DB.RequestSnapshot(r.Context(), i.ID, userFrom(r).ID)
	if err != nil {
		if strings.Contains(err.Error(), "conflict") {
			writeErr(w, http.StatusConflict, "a snapshot is already in progress for this instance")
			return
		}
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, sn)
}

func (s *Server) listSnapshots(w http.ResponseWriter, r *http.Request) {
	i := s.own(w, r)
	if i == nil {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	ss, err := s.DB.Snapshots(r.Context(), i.ID, limit)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshots": ss})
}

// reportSnapshot is called by the node agent with the outcome of a save.
func (s *Server) reportSnapshot(w http.ResponseWriter, r *http.Request) {
	if !s.nodeAuth(w, r) {
		return
	}
	var in struct {
		Node   string `json:"node"`
		Status string `json:"status"`
		Detail string `json:"detail"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !nameRe.MatchString(in.Node) {
		writeErr(w, http.StatusBadRequest, "invalid node name")
		return
	}
	sn, err := s.DB.ReportSnapshot(r.Context(), r.PathValue("sid"), in.Node, in.Status, in.Detail)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sn)
}

// metricsSummary is the JSON view of the metrics for the admin dashboard.
func (s *Server) metricsSummary(w http.ResponseWriter, r *http.Request) {
	snap, err := s.DB.Metrics(r.Context(), 5*time.Minute)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	m := s.metrics()
	m.mu.Lock()
	var total, errs5, errs4 uint64
	for k, n := range m.reqs {
		total += n
		switch {
		case strings.HasPrefix(k.code, "5"):
			errs5 += n
		case strings.HasPrefix(k.code, "4"):
			errs4 += n
		}
	}
	type route struct {
		Route    string  `json:"route"`
		Count    uint64  `json:"count"`
		AvgMilli float64 `json:"avg_ms"`
	}
	routes := []route{}
	for k, n := range m.durN {
		if n > 0 {
			routes = append(routes, route{k, n, m.durSum[k] / float64(n) * 1000})
		}
	}
	audits := map[string]uint64{}
	for k, v := range m.audits {
		audits[k] = v
	}
	uptime := time.Since(m.started).Seconds()
	m.mu.Unlock()
	// Busiest routes first, at most ten.
	for a := 0; a < len(routes); a++ {
		for b := a + 1; b < len(routes); b++ {
			if routes[b].Count > routes[a].Count || (routes[b].Count == routes[a].Count && routes[b].Route < routes[a].Route) {
				routes[a], routes[b] = routes[b], routes[a]
			}
		}
	}
	if len(routes) > 10 {
		routes = routes[:10]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":             s.Cfg.ReleaseVersion,
		"uptime_seconds":      int64(uptime),
		"users":               snap.Users,
		"admins":              snap.Admins,
		"instances":           snap.Instances,
		"instances_reporting": snap.FreshObserved,
		"audit_log_entries":   snap.AuditEvents,
		"requests_total":      total,
		"client_errors":       errs4,
		"server_errors":       errs5,
		"top_routes":          routes,
		"audit_events":        audits,
	})
}
