package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/auth"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

// health is deliberately minimal: no version, host, or dependency detail.
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	if err := s.DB.Ping(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type section struct {
	Heading string `json:"heading"`
	Body    string `json:"body"`
}

type legalDoc struct {
	Title    string    `json:"title"`
	Updated  string    `json:"updated"`
	Sections []section `json:"sections"`
}

const legalUpdated = "2026-12-12"

func (s *Server) privacy(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.privacyDoc())
}

func (s *Server) privacyDoc() legalDoc {
	return legalDoc{Title: "Privacy Policy", Updated: legalUpdated, Sections: []section{
		{"What we collect", "Account email, a password hash (never the password), billing status from our payment processor, and the configuration of the cache instances you create. If you opt in to text messages we store your phone number and the time and IP address of your consent."},
		{"Payments", "Card details are entered on our payment processor's hosted pages or fields and never reach our servers."},
		{"Analytics", "We record page views and click positions per page without cookies, IP addresses or user identifiers, and we honour Do Not Track and Global Privacy Control signals by recording nothing."},
		{"Contact form", "Messages you send through the contact form are kept in our customer records so we can reply."},
		{"Your choices", "You can change text-message consent, two-factor settings and API tokens from your account at any time, and ask us to delete your account and data."},
		{"Security", "Report security issues as described in /.well-known/security.txt."},
	}}
}

func (s *Server) terms(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.termsDoc())
}

func (s *Server) termsDoc() legalDoc {
	return legalDoc{Title: "Terms of Service", Updated: legalUpdated, Sections: []section{
		{"Service", "Cache Me Outside provides managed Redis-compatible cache instances. You are responsible for the data you store and for keeping your credentials and API tokens secret."},
		{"Acceptable use", "Do not use the service for unlawful content, to attack other systems, or to exceed your plan's resources on purpose."},
		{"Billing", "Paid plans are billed through our payment processor. Coupons apply as stated when redeemed and may be limited in uses."},
		{"SMS messaging terms", "Text messages are sent only if you opt in by checking the text-message consent box. Messages are account and service notifications; frequency varies. Message and data rates may apply. Reply STOP to opt out or HELP for help at any time. Consent is not a condition of purchase. We store your consent flag, its time and the IP address it came from, and we do not sell or share mobile numbers or consent data with third parties for marketing."},
		{"Availability and liability", "The service is provided as is, to the extent the law allows, without guarantees beyond any written service level agreement."},
		{"Changes", "We may update these terms; the date above shows the latest revision."},
	}}
}

func (s *Server) securityTxt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "max-age=86400")
	expires := time.Now().UTC().AddDate(1, 0, 0).Truncate(24 * time.Hour).Format(time.RFC3339)
	var b strings.Builder
	fmt.Fprintf(&b, "Contact: %s\nExpires: %s\nPreferred-Languages: en\n", s.Cfg.SecurityContact, expires)
	if s.Cfg.PublicURL != "" {
		fmt.Fprintf(&b, "Canonical: %s/.well-known/security.txt\n", strings.TrimRight(s.Cfg.PublicURL, "/"))
	}
	_, _ = w.Write([]byte(b.String()))
}

func (s *Server) contact(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name       string `json:"name"`
		Email      string `json:"email"`
		Company    string `json:"company"`
		Message    string `json:"message"`
		SMSConsent bool   `json:"sms_consent"`
		Website    string `json:"website"` // honeypot
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Website != "" { // bots fill hidden fields; pretend success
		writeJSON(w, http.StatusCreated, map[string]bool{"ok": true})
		return
	}
	in.Name, in.Email, in.Message = strings.TrimSpace(in.Name), strings.TrimSpace(in.Email), strings.TrimSpace(in.Message)
	if in.Name == "" || len(in.Name) > 200 || !validEmail(in.Email) || in.Message == "" || len(in.Message) > 5000 || len(in.Company) > 200 {
		writeErr(w, http.StatusBadRequest, "name, a valid email and a message are required")
		return
	}
	l := &store.Lead{Name: in.Name, Email: strings.ToLower(in.Email), Company: in.Company, Message: in.Message, SMSConsent: in.SMSConsent}
	if err := s.DB.CreateLead(r.Context(), l); err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]bool{"ok": true})
}

func viewportBucket(vw int) int {
	switch {
	case vw <= 0:
		return 0
	case vw <= 480:
		return 360
	case vw <= 1024:
		return 768
	case vw <= 1600:
		return 1440
	default:
		return 1920
	}
}

func (s *Server) analyticsEvent(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("DNT") == "1" || r.Header.Get("Sec-GPC") == "1" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var in struct {
		Kind string `json:"kind"`
		Path string `json:"path"`
		VW   int    `json:"vw"`
		VH   int    `json:"vh"`
		X    *int   `json:"x"`
		Y    *int   `json:"y"`
	}
	if !decode(w, r, &in) {
		return
	}
	path, _, _ := strings.Cut(in.Path, "?")
	path, _, _ = strings.Cut(path, "#")
	if (in.Kind != "pageview" && in.Kind != "click") || !strings.HasPrefix(path, "/") || len(path) > 200 {
		writeErr(w, http.StatusBadRequest, "invalid event")
		return
	}
	e := store.Event{Kind: in.Kind, Path: path, VW: viewportBucket(in.VW)}
	if in.Kind == "click" {
		if in.X == nil || in.Y == nil || *in.X < 0 || *in.X > 1000 || *in.Y < 0 || *in.Y > 1000 {
			writeErr(w, http.StatusBadRequest, "click needs x and y in 0..1000")
			return
		}
		e.X, e.Y = in.X, in.Y
	}
	if err := s.DB.AddEvent(r.Context(), e); err != nil {
		s.storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) heartbeat(w http.ResponseWriter, r *http.Request) {
	if !s.nodeAuth(w, r) {
		return
	}
	var in struct {
		Name    string `json:"name"`
		Version string `json:"version"`
		Healthy bool   `json:"healthy"`
		// Platform, Settling and LastStunMs come from cmo-agent's host
		// detection and stun guard.
		Platform   json.RawMessage `json:"platform"`
		Disk       json.RawMessage `json:"disk"`
		Settling   bool            `json:"settling"`
		LastStunMs int64           `json:"last_stun_ms"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !nameRe.MatchString(in.Name) || len(in.Version) > 64 {
		writeErr(w, http.StatusBadRequest, "invalid node name or version")
		return
	}
	if len(in.Platform) > 16<<10 || (len(in.Platform) > 0 && !json.Valid(in.Platform)) || in.LastStunMs < 0 {
		writeErr(w, http.StatusBadRequest, "invalid platform report")
		return
	}
	if len(in.Disk) > 4<<10 || (len(in.Disk) > 0 && !json.Valid(in.Disk)) {
		writeErr(w, http.StatusBadRequest, "invalid disk report")
		return
	}
	n := store.Node{Name: in.Name, Version: in.Version, Healthy: in.Healthy, Platform: in.Platform, Disk: in.Disk, LastStunMs: in.LastStunMs}
	if in.Settling {
		// Hold alarms for this node's instances while it settles after a live
		// migration or pause.
		n.SettlingUntil = time.Now().Add(90 * time.Second).Unix()
	}
	if err := s.DB.Heartbeat(r.Context(), n); err != nil {
		s.storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// nodeAuth checks the shared node token (constant time). Node endpoints are
// off (404) until CMO_NODE_TOKEN is set.
func (s *Server) nodeAuth(w http.ResponseWriter, r *http.Request) bool {
	if s.Cfg.NodeToken == "" {
		writeErr(w, http.StatusNotFound, "not found")
		return false
	}
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !auth.Equal(auth.Hash(tok), auth.Hash(s.Cfg.NodeToken)) {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return false
	}
	return true
}

// desired lists every instance's desired state for the node agents.
func (s *Server) desired(w http.ResponseWriter, r *http.Request) {
	if !s.nodeAuth(w, r) {
		return
	}
	is, err := s.DB.DesiredInstances(r.Context())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	snaps, err := s.DB.PendingSnapshots(r.Context())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"instances": is, "encryption_provider": s.Enc.Name(), "snapshots": snaps})
}

// report stores live state and metrics observed by a node agent.
func (s *Server) report(w http.ResponseWriter, r *http.Request) {
	if !s.nodeAuth(w, r) {
		return
	}
	var in struct {
		Node      string           `json:"node"`
		Instances []store.Observed `json:"instances"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !nameRe.MatchString(in.Node) || len(in.Instances) > 10000 {
		writeErr(w, http.StatusBadRequest, "invalid report")
		return
	}
	for _, o := range in.Instances {
		if o.Status != "running" && o.Status != "stopped" && o.Status != "error" {
			writeErr(w, http.StatusBadRequest, "invalid instance status")
			return
		}
	}
	n, err := s.DB.ReportObserved(r.Context(), in.Node, in.Instances)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"accepted": n})
}
