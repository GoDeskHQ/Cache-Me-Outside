package api

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/auth"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

var (
	evictionPolicies = []string{"noeviction", "allkeys-lru", "allkeys-lfu", "allkeys-random", "volatile-lru", "volatile-lfu", "volatile-random", "volatile-ttl"}
	settingKeys      = []string{"maxclients", "timeout", "notify-keyspace-events", "hz"}
	aclUserRe        = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,31}$`)
	aclRulesRe       = regexp.MustCompile(`^[A-Za-z0-9~*&+@:_|. -]{1,512}$`)
	settingValRe     = regexp.MustCompile(`^[A-Za-z0-9$]{0,32}$`)
	prefixRe         = regexp.MustCompile(`^[A-Za-z0-9:_.-]{0,64}$`)
)

// own loads an instance that belongs to the caller (404 otherwise, even for
// admins: instance data is per user).
func (s *Server) own(w http.ResponseWriter, r *http.Request) *store.Instance {
	i, err := s.DB.Instance(r.Context(), userFrom(r).ID, r.PathValue("id"))
	if err != nil {
		s.storeErr(w, err)
		return nil
	}
	return i
}

type instanceView struct {
	*store.Instance
	Settings  map[string]string `json:"settings"`
	Encrypted bool              `json:"encrypted"`
}

func view(i *store.Instance) instanceView {
	v := instanceView{Instance: i, Settings: map[string]string{}, Encrypted: i.EncryptionKeyRef != ""}
	_ = json.Unmarshal([]byte(i.ConfigJSON), &v.Settings)
	return v
}

func (s *Server) listInstances(w http.ResponseWriter, r *http.Request) {
	is, err := s.DB.Instances(r.Context(), userFrom(r).ID)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	out := make([]instanceView, 0, len(is))
	for k := range is {
		out = append(out, view(&is[k]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"instances": out})
}

func (s *Server) createInstance(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name           string `json:"name"`
		MemoryMB       int    `json:"memory_mb"`
		EvictionPolicy string `json:"eviction_policy"`
		Encrypted      bool   `json:"encrypted"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.MemoryMB == 0 {
		in.MemoryMB = 256
	}
	if in.EvictionPolicy == "" {
		in.EvictionPolicy = "allkeys-lru"
	}
	if !nameRe.MatchString(in.Name) || in.MemoryMB < 64 || in.MemoryMB > 65536 || !slices.Contains(evictionPolicies, in.EvictionPolicy) {
		writeErr(w, http.StatusBadRequest, "name (3-40 lowercase letters, digits, -), memory_mb 64-65536 and a valid eviction_policy required")
		return
	}
	i := &store.Instance{UserID: userFrom(r).ID, Name: in.Name, Status: "running", MemoryMB: in.MemoryMB, EvictionPolicy: in.EvictionPolicy, ConfigJSON: "{}", EncryptionProvider: "none"}
	if in.Encrypted {
		ref, err := s.Enc.CreateKey(r.Context(), "instance/"+in.Name)
		if err != nil {
			writeErr(w, http.StatusServiceUnavailable, "encryption at rest is not available")
			return
		}
		i.EncryptionProvider, i.EncryptionKeyRef = s.Enc.Name(), ref
	}
	if err := s.DB.CreateInstance(r.Context(), i); err != nil {
		if i.EncryptionKeyRef != "" {
			_ = s.Enc.DestroyKey(r.Context(), i.EncryptionKeyRef)
		}
		s.storeErr(w, err)
		return
	}
	if err := s.Prov.Create(r.Context(), i); err != nil {
		s.Log.Error("provision create", "err", err)
	}
	r.SetPathValue("id", i.ID) // the audit row targets the new instance
	writeJSON(w, http.StatusCreated, view(i))
}

func (s *Server) getInstance(w http.ResponseWriter, r *http.Request) {
	if i := s.own(w, r); i != nil {
		writeJSON(w, http.StatusOK, view(i))
	}
}

func (s *Server) configInstance(w http.ResponseWriter, r *http.Request) {
	var in struct {
		MemoryMB       *int              `json:"memory_mb"`
		EvictionPolicy *string           `json:"eviction_policy"`
		Settings       map[string]string `json:"settings"`
	}
	if !decode(w, r, &in) {
		return
	}
	i := s.own(w, r)
	if i == nil {
		return
	}
	if in.MemoryMB != nil {
		if *in.MemoryMB < 64 || *in.MemoryMB > 65536 {
			writeErr(w, http.StatusBadRequest, "memory_mb must be 64-65536")
			return
		}
		i.MemoryMB = *in.MemoryMB
	}
	if in.EvictionPolicy != nil {
		if !slices.Contains(evictionPolicies, *in.EvictionPolicy) {
			writeErr(w, http.StatusBadRequest, "unknown eviction_policy")
			return
		}
		i.EvictionPolicy = *in.EvictionPolicy
	}
	if in.Settings != nil {
		cur := view(i).Settings
		for k, v := range in.Settings {
			if !slices.Contains(settingKeys, k) || !settingValRe.MatchString(v) {
				writeErr(w, http.StatusBadRequest, "setting not allowed: "+k)
				return
			}
			if v == "" {
				delete(cur, k)
			} else {
				cur[k] = v
			}
		}
		b, _ := json.Marshal(cur)
		i.ConfigJSON = string(b)
	}
	if err := s.DB.UpdateInstance(r.Context(), i); err != nil {
		s.storeErr(w, err)
		return
	}
	_ = s.Prov.Apply(r.Context(), i)
	writeJSON(w, http.StatusOK, view(i))
}

func (s *Server) setStatus(w http.ResponseWriter, r *http.Request, status string) {
	i := s.own(w, r)
	if i == nil {
		return
	}
	var err error
	if status == "running" {
		err = s.Prov.Start(r.Context(), i)
	} else {
		err = s.Prov.Stop(r.Context(), i)
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, "provisioner error")
		return
	}
	i.Status = status
	if err := s.DB.UpdateInstance(r.Context(), i); err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view(i))
}

func (s *Server) startInstance(w http.ResponseWriter, r *http.Request) { s.setStatus(w, r, "running") }
func (s *Server) stopInstance(w http.ResponseWriter, r *http.Request)  { s.setStatus(w, r, "stopped") }

// deleteInstance needs ?confirm=<instance name>, so one click cannot destroy data.
func (s *Server) deleteInstance(w http.ResponseWriter, r *http.Request) {
	i := s.own(w, r)
	if i == nil {
		return
	}
	if r.URL.Query().Get("confirm") != i.Name {
		writeErr(w, http.StatusPreconditionRequired, "confirm deletion with ?confirm=<instance name>")
		return
	}
	if err := s.Prov.Delete(r.Context(), i); err != nil {
		writeErr(w, http.StatusBadGateway, "provisioner error")
		return
	}
	if err := s.DB.DeleteInstance(r.Context(), i.UserID, i.ID); err != nil {
		s.storeErr(w, err)
		return
	}
	if i.EncryptionKeyRef != "" {
		if err := s.Enc.DestroyKey(r.Context(), i.EncryptionKeyRef); err != nil {
			s.Log.Error("destroy key", "err", err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) instanceMetrics(w http.ResponseWriter, r *http.Request) {
	i := s.own(w, r)
	if i == nil {
		return
	}
	if o, err := s.DB.ObservedFor(r.Context(), i.ID); err == nil && time.Now().Unix()-o.UpdatedAt < 300 {
		writeJSON(w, http.StatusOK, map[string]any{"source": "agent", "status": o.Status, "used_memory_bytes": o.UsedMemoryBytes, "max_memory_bytes": o.MaxMemoryBytes,
			"keys": o.Keys, "ops_per_sec": o.OpsPerSec, "hit_ratio": o.HitRatio, "connected_clients": o.ConnectedClients, "updated_at": o.UpdatedAt})
		return
	}
	m, err := s.Prov.Metrics(r.Context(), i)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "metrics unavailable")
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (s *Server) listACL(w http.ResponseWriter, r *http.Request) {
	i := s.own(w, r)
	if i == nil {
		return
	}
	us, err := s.DB.ACLUsers(r.Context(), i.ID)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"acl_users": us})
}

func (s *Server) addACL(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Rules    string `json:"rules"`
	}
	if !decode(w, r, &in) {
		return
	}
	i := s.own(w, r)
	if i == nil {
		return
	}
	if in.Rules == "" {
		in.Rules = "~* &* +@all -@dangerous"
	}
	if !aclUserRe.MatchString(in.Username) || in.Username == "default" || !aclRulesRe.MatchString(in.Rules) {
		writeErr(w, http.StatusBadRequest, "invalid username or rules (passwords are generated, not set through rules)")
		return
	}
	pw := auth.RandomHex(24)
	u, err := s.DB.AddACLUser(r.Context(), i.ID, in.Username, auth.Hash(pw), in.Rules)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	_ = s.Prov.Apply(r.Context(), i)
	writeJSON(w, http.StatusCreated, map[string]any{"acl_user": u, "password": pw, "note": "shown once; store it securely"})
}

func (s *Server) deleteACL(w http.ResponseWriter, r *http.Request) {
	i := s.own(w, r)
	if i == nil {
		return
	}
	if err := s.DB.DeleteACLUser(r.Context(), i.ID, r.PathValue("username")); err != nil {
		s.storeErr(w, err)
		return
	}
	_ = s.Prov.Apply(r.Context(), i)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listKeys(w http.ResponseWriter, r *http.Request) {
	i := s.own(w, r)
	if i == nil {
		return
	}
	ks, err := s.DB.Keys(r.Context(), i.ID)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": ks})
}

func (s *Server) addKey(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Scope   string `json:"scope"`
		Prefix  string `json:"prefix"`
		TTLDays int    `json:"ttl_days"`
	}
	if !decode(w, r, &in) {
		return
	}
	i := s.own(w, r)
	if i == nil {
		return
	}
	if in.TTLDays == 0 {
		in.TTLDays = 90
	}
	if (in.Scope != "ro" && in.Scope != "rw") || !prefixRe.MatchString(in.Prefix) || in.TTLDays < 1 || in.TTLDays > 365 {
		writeErr(w, http.StatusBadRequest, "scope ro|rw, prefix (letters, digits, :_.-) and ttl_days 1-365 required")
		return
	}
	secret, sha := auth.NewToken("cmo_ik_")
	k := &store.InstanceKey{ID: "key-" + auth.RandomHex(6), Scope: in.Scope, Prefix: in.Prefix, ExpiresAt: time.Now().Add(time.Duration(in.TTLDays) * 24 * time.Hour).Unix()}
	if err := s.DB.AddKey(r.Context(), i.ID, k, sha); err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"key": k, "secret": secret, "note": "shown once; store it securely"})
}

func (s *Server) deleteKey(w http.ResponseWriter, r *http.Request) {
	i := s.own(w, r)
	if i == nil {
		return
	}
	if err := s.DB.DeleteKey(r.Context(), i.ID, r.PathValue("kid")); err != nil {
		s.storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
