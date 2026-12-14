package api

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/hv"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

// Hypervisor integrations: a user connects read-only API credentials for
// Proxmox VE, VMware vCenter, Nutanix Prism Central or Xen Orchestra, and
// /app/monitoring shows node, VM and container health plus HA state for the
// hosts behind their CMO nodes. Secrets are sealed at rest and never returned.

const hvSealPrefix = "hv:v1:"

var hvTagRe = regexp.MustCompile("^[A-Za-z0-9_.:-]{1,64}$")

func (s *Server) hvAEAD() cipher.AEAD {
	if s.Cfg.MemoryKey == "" {
		return nil
	}
	k := sha256.Sum256([]byte("cmo-hypervisor-v1:" + s.Cfg.MemoryKey))
	b, err := aes.NewCipher(k[:])
	if err != nil {
		return nil
	}
	g, _ := cipher.NewGCM(b)
	return g
}

func (s *Server) hvSeal(plain string) (string, error) {
	g := s.hvAEAD()
	if g == nil {
		return "", errors.New("set CMO_MEMORY_KEY on the server to store integration secrets")
	}
	nonce := make([]byte, g.NonceSize())
	_, _ = rand.Read(nonce)
	return hvSealPrefix + base64.StdEncoding.EncodeToString(g.Seal(nonce, nonce, []byte(plain), nil)), nil
}

func (s *Server) hvOpen(stored string) (string, error) {
	rest, ok := strings.CutPrefix(stored, hvSealPrefix)
	g := s.hvAEAD()
	if !ok || g == nil {
		return "", errors.New("integration secret cannot be unsealed")
	}
	b, err := base64.StdEncoding.DecodeString(rest)
	if err != nil || len(b) < g.NonceSize() {
		return "", errors.New("integration secret is damaged")
	}
	p, err := g.Open(nil, b[:g.NonceSize()], b[g.NonceSize():], nil)
	if err != nil {
		return "", errors.New("integration secret cannot be unsealed (CMO_MEMORY_KEY changed?)")
	}
	return string(p), nil
}

func (s *Server) hvClient() *hv.Client {
	return &hv.Client{AllowPrivate: s.Cfg.HypervisorAllowPrivate, AllowHTTP: s.Cfg.HypervisorAllowHTTP, Timeout: 10 * time.Second}
}

func (s *Server) listHypervisors(w http.ResponseWriter, r *http.Request) {
	hs, err := s.DB.Hypervisors(r.Context(), userFrom(r).ID)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"integrations": hs, "kinds": hv.Kinds, "secrets_enabled": s.Cfg.MemoryKey != ""})
}

func (s *Server) createHypervisor(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind      string `json:"kind"`
		Name      string `json:"name"`
		BaseURL   string `json:"base_url"`
		User      string `json:"user"`
		Secret    string `json:"secret"`
		VerifyTLS *bool  `json:"verify_tls"`
		MatchTag  string `json:"match_tag"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Name, in.User, in.MatchTag = strings.TrimSpace(in.Name), strings.TrimSpace(in.User), strings.TrimSpace(in.MatchTag)
	if in.MatchTag == "" {
		in.MatchTag = "cmo"
	}
	switch {
	case !slices.Contains(hv.Kinds, in.Kind):
		writeErr(w, http.StatusBadRequest, "kind must be one of proxmox, vsphere, nutanix, xo")
		return
	case in.Name == "" || len(in.Name) > 64 || len(in.User) > 128 || in.Secret == "" || len(in.Secret) > 4096:
		writeErr(w, http.StatusBadRequest, "name and secret are required")
		return
	case in.Kind != "xo" && in.User == "":
		writeErr(w, http.StatusBadRequest, "user (or Proxmox token id user@realm!token) is required")
		return
	case !hvTagRe.MatchString(in.MatchTag):
		writeErr(w, http.StatusBadRequest, "invalid match tag")
		return
	}
	base, err := s.hvClient().ValidateURL(in.BaseURL)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	sealed, err := s.hvSeal(in.Secret)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	h := &store.Hypervisor{UserID: userFrom(r).ID, Kind: in.Kind, Name: in.Name, BaseURL: base, User: in.User, SecretSealed: sealed, VerifyTLS: in.VerifyTLS == nil || *in.VerifyTLS, MatchTag: in.MatchTag}
	if err := s.DB.CreateHypervisor(r.Context(), h); err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, h)
}

func (s *Server) deleteHypervisor(w http.ResponseWriter, r *http.Request) {
	if err := s.DB.DeleteHypervisor(r.Context(), userFrom(r).ID, r.PathValue("id")); err != nil {
		s.storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type hvResult struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Kind     string       `json:"kind"`
	Status   string       `json:"status"` // ok or error
	Error    string       `json:"error,omitempty"`
	Snapshot *hv.Snapshot `json:"snapshot,omitempty"`
	Others   int          `json:"other_guests"` // guests that are not CMO hosts (not listed)
}

func (s *Server) fetchHV(ctx context.Context, h store.Hypervisor, cmoNodes []string) hvResult {
	out := hvResult{ID: h.ID, Name: h.Name, Kind: h.Kind, Status: "error"}
	sec, err := s.hvOpen(h.SecretSealed)
	if err == nil {
		var snap *hv.Snapshot
		snap, err = s.hvClient().Fetch(ctx, hv.Config{Kind: h.Kind, BaseURL: h.BaseURL, User: h.User, Secret: sec, VerifyTLS: h.VerifyTLS, MatchTag: h.MatchTag}, cmoNodes)
		if err == nil {
			cmo := snap.Guests[:0]
			for _, g := range snap.Guests {
				if g.CMO {
					cmo = append(cmo, g)
				} else {
					out.Others++
				}
			}
			snap.Guests = cmo
			out.Status, out.Snapshot = "ok", snap
		}
	}
	if err != nil {
		out.Error = err.Error()
	}
	_ = s.DB.SetHypervisorStatus(context.WithoutCancel(ctx), h.ID, out.Status, out.Error)
	return out
}

func (s *Server) cmoNodeNames(r *http.Request) []string {
	ns, _ := s.DB.Nodes(r.Context(), 24*time.Hour)
	out := []string{}
	for _, n := range ns {
		out = append(out, n.Name)
	}
	return out
}

func (s *Server) hypervisorStatus(w http.ResponseWriter, r *http.Request) {
	hs, err := s.DB.Hypervisors(r.Context(), userFrom(r).ID)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	names := s.cmoNodeNames(r)
	res := make([]hvResult, len(hs))
	var wg sync.WaitGroup
	for i := range hs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res[i] = s.fetchHV(r.Context(), hs[i], names)
		}(i)
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, map[string]any{"results": res, "generated_at": time.Now().Unix()})
}

func (s *Server) testHypervisor(w http.ResponseWriter, r *http.Request) {
	h, err := s.DB.Hypervisor(r.Context(), userFrom(r).ID, r.PathValue("id"))
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.fetchHV(r.Context(), *h, s.cmoNodeNames(r)))
}

// adminHypervisors is host ops: every integration's health (no secrets) and
// the platform each CMO node reported.
func (s *Server) adminHypervisors(w http.ResponseWriter, r *http.Request) {
	hs, err := s.DB.AllHypervisors(r.Context())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	nodes, err := s.DB.Nodes(r.Context(), 2*time.Minute)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	byKind := map[string]int{}
	failing := 0
	for _, h := range hs {
		byKind[h.Kind]++
		if h.LastStatus == "error" {
			failing++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"integrations": hs, "by_kind": byKind, "failing": failing, "nodes": nodes,
		"allow_private": s.Cfg.HypervisorAllowPrivate, "secrets_enabled": s.Cfg.MemoryKey != ""})
}
