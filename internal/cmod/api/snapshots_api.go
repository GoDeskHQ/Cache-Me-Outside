package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

const (
	snapshotDefaultTTL = 300
	snapshotMaxTTL     = 30 * 86400
)

type snapshotInput struct {
	OpenPRs         int             `json:"open_prs"`
	LastGreenCommit string          `json:"last_green_commit"`
	LiveVersion     string          `json:"live_version"`
	Health          string          `json:"health"`
	Metadata        json.RawMessage `json:"metadata"`
	TTLSeconds      int64           `json:"ttl_seconds"`
}

func validateSnapshotProject(project string) bool {
	return memKeyRe.MatchString(project)
}

func parseSnapshotInput(project string, in snapshotInput) (store.ProjectSnapshot, string) {
	if !validateSnapshotProject(project) {
		return store.ProjectSnapshot{}, "invalid project name"
	}
	if in.OpenPRs < 0 || in.OpenPRs > 100000 {
		return store.ProjectSnapshot{}, "open_prs must be 0-100000"
	}
	in.LastGreenCommit = strings.TrimSpace(in.LastGreenCommit)
	if len(in.LastGreenCommit) > 128 {
		return store.ProjectSnapshot{}, "last_green_commit too long"
	}
	in.LiveVersion = strings.TrimSpace(in.LiveVersion)
	if len(in.LiveVersion) > 128 {
		return store.ProjectSnapshot{}, "live_version too long"
	}
	in.Health = strings.ToLower(strings.TrimSpace(in.Health))
	if in.Health == "" {
		in.Health = "unknown"
	}
	if len(in.Health) > 32 {
		return store.ProjectSnapshot{}, "health too long"
	}
	ttl := in.TTLSeconds
	if ttl == 0 {
		ttl = snapshotDefaultTTL
	}
	if ttl < 1 || ttl > snapshotMaxTTL {
		return store.ProjectSnapshot{}, "ttl_seconds must be 1-2592000"
	}
	meta := json.RawMessage("{}")
	if len(in.Metadata) > 0 {
		if len(in.Metadata) > 64<<10 {
			return store.ProjectSnapshot{}, "metadata too large (max 64 KiB)"
		}
		var obj map[string]any
		if err := json.Unmarshal(in.Metadata, &obj); err != nil || obj == nil {
			return store.ProjectSnapshot{}, "metadata must be a JSON object"
		}
		meta = in.Metadata
	}
	return store.ProjectSnapshot{
		Project:         project,
		OpenPRs:         in.OpenPRs,
		LastGreenCommit: in.LastGreenCommit,
		LiveVersion:     in.LiveVersion,
		Health:          in.Health,
		Metadata:        meta,
		TTLSeconds:      ttl,
	}, ""
}

func (s *Server) putProjectSnapshot(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	var in snapshotInput
	if !decode(w, r, &in) {
		return
	}
	snap, bad := parseSnapshotInput(project, in)
	if bad != "" {
		writeErr(w, http.StatusBadRequest, bad)
		return
	}
	saved, err := s.DB.PutProjectSnapshot(r.Context(), userFrom(r).ID, snap)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) getProjectSnapshot(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	if !validateSnapshotProject(project) {
		writeErr(w, http.StatusBadRequest, "invalid project name")
		return
	}
	snap, err := s.DB.GetProjectSnapshot(r.Context(), userFrom(r).ID, project)
	if errors.Is(err, store.ErrNotFound) {
		s.incSnapshotHit("miss")
		s.storeErr(w, err)
		return
	}
	if err != nil {
		s.storeErr(w, err)
		return
	}
	if snap.Stale {
		s.incSnapshotHit("stale")
	} else {
		s.incSnapshotHit("hit")
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) listProjectSnapshots(w http.ResponseWriter, r *http.Request) {
	snaps, err := s.DB.ListProjectSnapshots(r.Context(), userFrom(r).ID)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	staleCount := 0
	for _, sn := range snaps {
		if sn.Stale {
			staleCount++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"snapshots":   snaps,
		"count":       len(snaps),
		"stale_count": staleCount,
	})
}

func (s *Server) deleteProjectSnapshot(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	if !validateSnapshotProject(project) {
		writeErr(w, http.StatusBadRequest, "invalid project name")
		return
	}
	if err := s.DB.DeleteProjectSnapshot(r.Context(), userFrom(r).ID, project); err != nil {
		s.storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) invalidateProjectSnapshot(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	if !validateSnapshotProject(project) {
		writeErr(w, http.StatusBadRequest, "invalid project name")
		return
	}
	snap, err := s.DB.InvalidateProjectSnapshot(r.Context(), userFrom(r).ID, project)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	s.incSnapshotInvalidation("api", 1)
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) webhookSecretFor(source string) string {
	src := strings.ToLower(strings.TrimSpace(source))
	if src != "" && len(s.Cfg.SnapshotWebhookSecrets) > 0 {
		if sec := s.Cfg.SnapshotWebhookSecrets[src]; sec != "" {
			return sec
		}
	}
	return s.Cfg.SnapshotWebhookSecret
}

func verifyWebhookHMAC(secret string, body []byte, sigHeader, tsHeader string) bool {
	sigHeader = strings.TrimSpace(sigHeader)
	if sigHeader == "" {
		return false
	}
	sigHex := strings.TrimPrefix(sigHeader, "sha256=")
	sigHex = strings.TrimPrefix(sigHex, "SHA256=")
	got, err := hex.DecodeString(sigHex)
	if err != nil || len(got) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	if hmac.Equal(got, mac.Sum(nil)) {
		return true
	}
	if tsHeader != "" {
		mac2 := hmac.New(sha256.New, []byte(secret))
		mac2.Write([]byte(tsHeader))
		mac2.Write([]byte("."))
		mac2.Write(body)
		if hmac.Equal(got, mac2.Sum(nil)) {
			return true
		}
	}
	return false
}

// snapshotWebhookInvalidate accepts signed push, PR, release, or deploy
// webhook events and marks matching cached project snapshots stale.
func (s *Server) snapshotWebhookInvalidate(w http.ResponseWriter, r *http.Request) {
	source := strings.ToLower(strings.TrimSpace(r.Header.Get("X-CMO-Webhook-Source")))
	if source == "" {
		source = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("source")))
	}
	if source == "" {
		source = "default"
	}
	secret := s.webhookSecretFor(source)
	if secret == "" {
		writeErr(w, http.StatusServiceUnavailable, "snapshot webhook secret is not configured")
		return
	}

	tsHeader := strings.TrimSpace(r.Header.Get("X-CMO-Timestamp"))
	if tsHeader != "" {
		ts, err := strconv.ParseInt(tsHeader, 10, 64)
		if err != nil || ts <= 0 {
			writeErr(w, http.StatusUnauthorized, "invalid webhook timestamp")
			return
		}
		window := s.Cfg.SnapshotWebhookReplaySeconds
		if window == 0 {
			window = 300
		}
		diff := s.DB.Now().Unix() - ts
		if diff < 0 {
			diff = -diff
		}
		if diff > window {
			s.record(r, nil, "", "snapshot.webhook_invalidate", source, "rejected_replay", map[string]any{"source": source, "drift_seconds": diff})
			writeErr(w, http.StatusUnauthorized, "webhook timestamp outside replay tolerance")
			return
		}
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "could not read body")
		return
	}

	sigHeader := r.Header.Get("X-CMO-Signature-256")
	if sigHeader == "" {
		sigHeader = r.Header.Get("X-GitGoat-Signature-256")
	}
	if sigHeader == "" {
		sigHeader = r.Header.Get("X-Hub-Signature-256")
	}
	if !verifyWebhookHMAC(secret, body, sigHeader, tsHeader) {
		s.record(r, nil, "", "snapshot.webhook_invalidate", source, "rejected_signature", map[string]any{"source": source})
		writeErr(w, http.StatusUnauthorized, "invalid webhook signature")
		return
	}

	var payload struct {
		Project    string   `json:"project"`
		Projects   []string `json:"projects"`
		Event      string   `json:"event"`
		Repository struct {
			Name     string `json:"name"`
			FullName string `json:"full_name"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}

	event := strings.TrimSpace(payload.Event)
	if event == "" {
		for _, hdr := range []string{"X-CMO-Event", "X-GitGoat-Event", "X-GitHub-Event"} {
			if v := strings.TrimSpace(r.Header.Get(hdr)); v != "" {
				event = v
				break
			}
		}
	}
	if event == "" {
		event = "webhook"
	}

	seen := map[string]bool{}
	projects := []string{}
	addProj := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || !validateSnapshotProject(p) || seen[p] {
			return
		}
		seen[p] = true
		projects = append(projects, p)
	}
	addProj(payload.Project)
	for _, p := range payload.Projects {
		addProj(p)
	}
	addProj(payload.Repository.Name)
	addProj(payload.Repository.FullName)

	if len(projects) == 0 {
		writeErr(w, http.StatusBadRequest, "no valid project name found in webhook payload")
		return
	}

	var totalInvalidated int64
	for _, proj := range projects {
		n, err := s.DB.InvalidateProjectSnapshotsByProject(r.Context(), proj)
		if err != nil {
			s.storeErr(w, err)
			return
		}
		totalInvalidated += n
	}

	s.incSnapshotInvalidation("webhook", totalInvalidated)
	s.record(r, nil, "", "snapshot.webhook_invalidate", strings.Join(projects, ","), "ok", map[string]any{
		"source":      source,
		"event":       event,
		"projects":    projects,
		"invalidated": totalInvalidated,
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"source":      source,
		"event":       event,
		"projects":    projects,
		"invalidated": totalInvalidated,
	})
}
