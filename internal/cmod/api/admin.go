package api

import (
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

var (
	couponRe = regexp.MustCompile(`^[A-Za-z0-9_-]{3,32}$`)
	nameRe   = regexp.MustCompile(`^[a-z][a-z0-9-]{1,38}[a-z0-9]$`)
	phoneRe  = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)
	dayRe    = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

func (s *Server) listCoupons(w http.ResponseWriter, r *http.Request) {
	cs, err := s.DB.ListCoupons(r.Context())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"coupons": cs})
}

func (s *Server) createCoupon(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code       string `json:"code"`
		PercentOff int    `json:"percent_off"`
		Enabled    *bool  `json:"enabled"`
		MaxUses    *int64 `json:"max_uses"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !couponRe.MatchString(in.Code) || in.PercentOff < 1 || in.PercentOff > 100 || (in.MaxUses != nil && *in.MaxUses < 0) {
		writeErr(w, http.StatusBadRequest, "code (3-32 letters, digits, - or _), percent_off 1-100 and max_uses >= 0 required")
		return
	}
	c := &store.Coupon{Code: in.Code, PercentOff: in.PercentOff, Enabled: in.Enabled == nil || *in.Enabled, MaxUses: in.MaxUses}
	if err := s.DB.CreateCoupon(r.Context(), c); err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) updateCoupon(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PercentOff   *int   `json:"percent_off"`
		Enabled      *bool  `json:"enabled"`
		MaxUses      *int64 `json:"max_uses"`
		ClearMaxUses bool   `json:"clear_max_uses"`
	}
	if !decode(w, r, &in) {
		return
	}
	c, err := s.DB.Coupon(r.Context(), r.PathValue("code"))
	if err != nil {
		s.storeErr(w, err)
		return
	}
	if in.PercentOff != nil {
		if *in.PercentOff < 1 || *in.PercentOff > 100 {
			writeErr(w, http.StatusBadRequest, "percent_off must be 1-100")
			return
		}
		c.PercentOff = *in.PercentOff
	}
	if in.Enabled != nil {
		c.Enabled = *in.Enabled
	}
	if in.MaxUses != nil {
		if *in.MaxUses < 0 {
			writeErr(w, http.StatusBadRequest, "max_uses must be >= 0")
			return
		}
		c.MaxUses = in.MaxUses
	}
	if in.ClearMaxUses {
		c.MaxUses = nil
	}
	if err := s.DB.UpdateCoupon(r.Context(), c); err != nil {
		s.storeErr(w, err)
		return
	}
	c, _ = s.DB.Coupon(r.Context(), c.Code)
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) deleteCoupon(w http.ResponseWriter, r *http.Request) {
	if err := s.DB.DeleteCoupon(r.Context(), r.PathValue("code")); err != nil {
		s.storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) heatmap(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	path := q.Get("path")
	if path == "" {
		path = "/"
	}
	now := time.Now().UTC()
	from, to := q.Get("from"), q.Get("to")
	if from == "" {
		from = now.AddDate(0, 0, -30).Format("2006-01-02")
	}
	if to == "" {
		to = now.Format("2006-01-02")
	}
	grid, _ := strconv.Atoi(q.Get("grid"))
	if grid == 0 {
		grid = 20
	}
	vw, _ := strconv.Atoi(q.Get("vw"))
	if !dayRe.MatchString(from) || !dayRe.MatchString(to) || grid < 2 || grid > 100 {
		writeErr(w, http.StatusBadRequest, "from/to must be YYYY-MM-DD and grid 2-100")
		return
	}
	h, err := s.DB.Heatmap(r.Context(), path, from, to, viewportBucket(vw), grid)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h)
}

func (s *Server) listLeads(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	if status != "" && !slices.Contains(store.LeadStatuses, status) {
		writeErr(w, http.StatusBadRequest, "unknown status")
		return
	}
	ls, err := s.DB.Leads(r.Context(), status, r.URL.Query().Get("include_deleted") == "1")
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"leads": ls, "statuses": store.LeadStatuses})
}

func (s *Server) getLead(w http.ResponseWriter, r *http.Request) {
	l, err := s.DB.Lead(r.Context(), r.PathValue("id"))
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, l)
}

func (s *Server) patchLead(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Status *string `json:"status"`
		Note   *string `json:"note"`
	}
	if !decode(w, r, &in) {
		return
	}
	id := r.PathValue("id")
	if in.Status != nil {
		if !slices.Contains(store.LeadStatuses, *in.Status) {
			writeErr(w, http.StatusBadRequest, "unknown status")
			return
		}
		if err := s.DB.SetLeadStatus(r.Context(), id, *in.Status); err != nil {
			s.storeErr(w, err)
			return
		}
	}
	if in.Note != nil {
		if *in.Note == "" || len(*in.Note) > 5000 {
			writeErr(w, http.StatusBadRequest, "note must be 1-5000 characters")
			return
		}
		if err := s.DB.AddLeadNote(r.Context(), id, userFrom(r).ID, *in.Note); err != nil {
			s.storeErr(w, err)
			return
		}
	}
	s.getLead(w, r)
}

func (s *Server) deleteLead(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.DB.SoftDeleteLead(r.Context(), id); err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "undo": "/api/admin/crm/leads/" + id + "/restore"})
}

func (s *Server) restoreLead(w http.ResponseWriter, r *http.Request) {
	if err := s.DB.RestoreLead(r.Context(), r.PathValue("id")); err != nil {
		s.storeErr(w, err)
		return
	}
	s.getLead(w, r)
}

func (s *Server) ops(w http.ResponseWriter, r *http.Request) {
	nodes, err := s.DB.Nodes(r.Context(), 2*time.Minute)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	counts, err := s.DB.InstanceCounts(r.Context())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	users, err := s.DB.ListUsers(r.Context())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	schema, _ := s.DB.SchemaVersion(r.Context())
	var total int64
	for _, n := range counts {
		total += n
	}
	healthy := 0
	for _, n := range nodes {
		if n.Healthy && !n.Stale {
			healthy++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"instances": map[string]any{"total": total, "by_status": counts},
		"nodes":     map[string]any{"total": len(nodes), "healthy": healthy, "list": nodes},
		"users":     len(users),
		"updater": map[string]any{
			"self_update_enabled": s.Cfg.SelfUpdateEnabled,
			"channel":             s.Cfg.ReleaseChannel,
			"current_release":     s.Cfg.ReleaseVersion,
		},
		"encryption_provider": s.Enc.Name(),
		"schema_version":      schema,
	})
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	us, err := s.DB.ListUsers(r.Context())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": us})
}
