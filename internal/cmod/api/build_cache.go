package api

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

// RailYard shared build-cache index & metadata API with short-lived runner
// leases and coordinated LRU/size-cap eviction.

var (
	bcNamespaceRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	bcKeyRe       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/@-]{0,255}$`)
	bcRunnerRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
	bcDigestRe    = regexp.MustCompile(`^(sha256:)?[a-fA-F0-9]{16,128}$`)
	bcTagRe       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:=-]{0,63}$`)
)

const (
	bcMaxLeaseTTL = 3600
	bcDefLeaseTTL = 300
	bcMaxEntryTTL = 365 * 86400
	bcMaxTags     = 32
)

func (s *Server) registerBuildCacheRoutes(m *http.ServeMux) {
	m.HandleFunc("PUT /api/build-cache/entries/{namespace}/{key...}", s.authed(s.putBuildCacheEntry))
	m.HandleFunc("GET /api/build-cache/entries/{namespace}/{key...}", s.authed(s.getBuildCacheEntry))
	m.HandleFunc("GET /api/build-cache/entries", s.authed(s.listBuildCacheEntries))
	m.HandleFunc("POST /api/build-cache/leases", s.authed(s.acquireBuildCacheLease))
	m.HandleFunc("DELETE /api/build-cache/leases/{id}", s.authed(s.releaseBuildCacheLease))
	m.HandleFunc("POST /api/build-cache/evict", s.authed(s.audited("build_cache.evict", s.evictBuildCacheEntries)))
}

func validStorageTier(t string) bool {
	return t == "memory" || t == "disk" || t == "remote"
}

func (s *Server) putBuildCacheEntry(w http.ResponseWriter, r *http.Request) {
	ns := r.PathValue("namespace")
	key := r.PathValue("key")
	if !bcNamespaceRe.MatchString(ns) || !bcKeyRe.MatchString(key) {
		writeErr(w, http.StatusBadRequest, "invalid namespace or cache key")
		return
	}
	var in struct {
		Digest      string   `json:"digest"`
		SizeBytes   int64    `json:"size_bytes"`
		RunnerID    string   `json:"runner_id"`
		MachineID   string   `json:"machine_id"`
		StorageTier string   `json:"storage_tier"`
		StorageURI  string   `json:"storage_uri"`
		Tags        []string `json:"tags"`
		TTLSeconds  int64    `json:"ttl_seconds"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !bcDigestRe.MatchString(in.Digest) {
		writeErr(w, http.StatusBadRequest, "digest must be a valid hex or sha256:<hex> checksum")
		return
	}
	if in.SizeBytes < 0 {
		writeErr(w, http.StatusBadRequest, "size_bytes must be >= 0")
		return
	}
	if in.RunnerID != "" && !bcRunnerRe.MatchString(in.RunnerID) {
		writeErr(w, http.StatusBadRequest, "invalid runner_id")
		return
	}
	if in.MachineID != "" && !bcRunnerRe.MatchString(in.MachineID) {
		writeErr(w, http.StatusBadRequest, "invalid machine_id")
		return
	}
	if in.StorageTier == "" {
		in.StorageTier = "disk"
	}
	if !validStorageTier(in.StorageTier) {
		writeErr(w, http.StatusBadRequest, "storage_tier must be memory, disk, or remote")
		return
	}
	if len(in.StorageURI) > 1024 {
		writeErr(w, http.StatusBadRequest, "storage_uri is too long")
		return
	}
	if in.TTLSeconds < 0 || in.TTLSeconds > bcMaxEntryTTL {
		writeErr(w, http.StatusBadRequest, "ttl_seconds out of range")
		return
	}
	if len(in.Tags) > bcMaxTags {
		writeErr(w, http.StatusBadRequest, "too many tags")
		return
	}
	for _, t := range in.Tags {
		if !bcTagRe.MatchString(t) {
			writeErr(w, http.StatusBadRequest, "invalid tag")
			return
		}
	}

	entry, err := s.DB.PutBuildCacheEntry(r.Context(), store.BuildCacheEntry{
		UserID:      userFrom(r).ID,
		Namespace:   ns,
		Key:         key,
		Digest:      in.Digest,
		SizeBytes:   in.SizeBytes,
		RunnerID:    in.RunnerID,
		MachineID:   in.MachineID,
		StorageTier: in.StorageTier,
		StorageURI:  in.StorageURI,
		Tags:        in.Tags,
		TTLSeconds:  in.TTLSeconds,
	})
	if err != nil {
		s.storeErr(w, err)
		return
	}
	entry.UserID = ""
	writeJSON(w, http.StatusOK, map[string]any{"entry": entry})
}

func (s *Server) getBuildCacheEntry(w http.ResponseWriter, r *http.Request) {
	ns := r.PathValue("namespace")
	key := r.PathValue("key")
	if !bcNamespaceRe.MatchString(ns) || !bcKeyRe.MatchString(key) {
		writeErr(w, http.StatusBadRequest, "invalid namespace or cache key")
		return
	}
	entry, lease, err := s.DB.GetBuildCacheEntry(r.Context(), userFrom(r).ID, ns, key)
	if errors.Is(err, store.ErrNotFound) {
		s.buildCacheMetrics().recordMiss()
		writeErr(w, http.StatusNotFound, "build-cache entry not found")
		return
	}
	if err != nil {
		s.storeErr(w, err)
		return
	}
	s.buildCacheMetrics().recordHit()
	entry.UserID = ""
	if lease != nil {
		lease.UserID = ""
	}

	reqRunner := strings.TrimSpace(r.URL.Query().Get("runner_id"))
	reqMachine := strings.TrimSpace(r.URL.Query().Get("machine_id"))
	sameRunner := reqRunner != "" && entry.RunnerID != "" && reqRunner == entry.RunnerID
	sameMachine := reqMachine != "" && entry.MachineID != "" && reqMachine == entry.MachineID
	hint := "remote"
	switch {
	case sameRunner:
		hint = "local-runner"
	case sameMachine:
		hint = "local-machine"
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"entry":  entry,
		"lease":  lease,
		"leased": lease != nil,
		"locality": map[string]any{
			"runner_id":    entry.RunnerID,
			"machine_id":   entry.MachineID,
			"storage_tier": entry.StorageTier,
			"storage_uri":  entry.StorageURI,
			"same_runner":  sameRunner,
			"same_machine": sameMachine,
			"hint":         hint,
		},
	})
}

func (s *Server) listBuildCacheEntries(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ns := strings.TrimSpace(q.Get("namespace"))
	prefix := strings.TrimSpace(q.Get("prefix"))
	tier := strings.TrimSpace(q.Get("tier"))
	if ns != "" && !bcNamespaceRe.MatchString(ns) {
		writeErr(w, http.StatusBadRequest, "invalid namespace")
		return
	}
	if tier != "" && !validStorageTier(tier) {
		writeErr(w, http.StatusBadRequest, "storage_tier must be memory, disk, or remote")
		return
	}
	limit := 200
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 500 {
			writeErr(w, http.StatusBadRequest, "limit must be between 1 and 500")
			return
		}
		limit = n
	}

	items, err := s.DB.ListBuildCacheEntries(r.Context(), userFrom(r).ID, store.ListBuildCacheFilter{
		Namespace: ns,
		Prefix:    prefix,
		Tier:      tier,
		Limit:     limit,
	})
	if err != nil {
		s.storeErr(w, err)
		return
	}
	for i := range items {
		items[i].Entry.UserID = ""
		if items[i].Lease != nil {
			items[i].Lease.UserID = ""
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": items, "count": len(items)})
}

func (s *Server) acquireBuildCacheLease(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Namespace  string `json:"namespace"`
		Key        string `json:"key"`
		RunnerID   string `json:"runner_id"`
		MachineID  string `json:"machine_id"`
		Purpose    string `json:"purpose"`
		TTLSeconds int64  `json:"ttl_seconds"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !bcNamespaceRe.MatchString(in.Namespace) || !bcKeyRe.MatchString(in.Key) {
		writeErr(w, http.StatusBadRequest, "invalid namespace or cache key")
		return
	}
	if !bcRunnerRe.MatchString(in.RunnerID) {
		writeErr(w, http.StatusBadRequest, "runner_id is required")
		return
	}
	if in.MachineID != "" && !bcRunnerRe.MatchString(in.MachineID) {
		writeErr(w, http.StatusBadRequest, "invalid machine_id")
		return
	}
	if in.Purpose == "" {
		in.Purpose = "build"
	}
	if in.Purpose != "build" && in.Purpose != "write" && in.Purpose != "evict" {
		writeErr(w, http.StatusBadRequest, "purpose must be build, write, or evict")
		return
	}
	if in.TTLSeconds == 0 {
		in.TTLSeconds = bcDefLeaseTTL
	}
	if in.TTLSeconds < 1 || in.TTLSeconds > bcMaxLeaseTTL {
		writeErr(w, http.StatusBadRequest, "ttl_seconds must be between 1 and 3600")
		return
	}

	lease, renewed, err := s.DB.AcquireBuildCacheLease(r.Context(), store.BuildCacheLease{
		UserID:    userFrom(r).ID,
		Namespace: in.Namespace,
		Key:       in.Key,
		RunnerID:  in.RunnerID,
		MachineID: in.MachineID,
		Purpose:   in.Purpose,
	}, in.TTLSeconds)
	if errors.Is(err, store.ErrLeaseHeld) {
		lease.UserID = ""
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":        "lease already held by another runner",
			"active_lease": lease,
		})
		return
	}
	if err != nil {
		s.storeErr(w, err)
		return
	}
	lease.UserID = ""
	status := http.StatusCreated
	if renewed {
		status = http.StatusOK
	}
	writeJSON(w, status, map[string]any{"lease": lease, "renewed": renewed})
}

func (s *Server) releaseBuildCacheLease(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "lease id is required")
		return
	}
	runnerID := strings.TrimSpace(r.URL.Query().Get("runner_id"))
	err := s.DB.ReleaseBuildCacheLease(r.Context(), userFrom(r).ID, id, runnerID)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"released": true, "id": id})
}

func (s *Server) evictBuildCacheEntries(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Namespace        string `json:"namespace"`
		Tier             string `json:"tier"`
		MaxBytes         *int64 `json:"max_bytes"`
		OlderThanSeconds int64  `json:"older_than_seconds"`
		DryRun           bool   `json:"dry_run"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Namespace != "" && !bcNamespaceRe.MatchString(in.Namespace) {
		writeErr(w, http.StatusBadRequest, "invalid namespace")
		return
	}
	if in.Tier != "" && !validStorageTier(in.Tier) {
		writeErr(w, http.StatusBadRequest, "storage_tier must be memory, disk, or remote")
		return
	}
	if in.MaxBytes != nil && *in.MaxBytes < 0 {
		writeErr(w, http.StatusBadRequest, "max_bytes must be >= 0")
		return
	}
	if in.OlderThanSeconds < 0 {
		writeErr(w, http.StatusBadRequest, "older_than_seconds must be >= 0")
		return
	}

	res, err := s.DB.EvictBuildCacheEntries(r.Context(), userFrom(r).ID, store.EvictBuildCacheInput{
		Namespace:        in.Namespace,
		Tier:             in.Tier,
		MaxBytes:         in.MaxBytes,
		OlderThanSeconds: in.OlderThanSeconds,
		DryRun:           in.DryRun,
	})
	if err != nil {
		s.storeErr(w, err)
		return
	}
	if !res.DryRun {
		s.buildCacheMetrics().recordEvictions(res.EvictedCount)
	}
	writeJSON(w, http.StatusOK, res)
}
