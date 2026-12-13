package api

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

// Agent memory service: banks of typed memories with supersession, as-of
// recall, session briefs, conflicts, reflect, import and export, retention,
// content-addressed artefacts, checkpoints, locks and a recall evaluation
// harness. Content is sealed with AES-256-GCM when CMO_MEMORY_KEY is set.

var (
	memKeyRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,127}$`)
	memTagRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9_.:-]{0,31}$`)
	memSessRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,63}$`)
	hashRe    = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

const (
	memMaxContent   = 16 << 10
	memMaxTTL       = 10 * 365 * 86400
	artifactMax     = 512 << 10
	artifactQuota   = 50 << 20
	memSealedPrefix = "enc:v1:"
)

func (s *Server) memAEAD() cipher.AEAD {
	if s.Cfg.MemoryKey == "" {
		return nil
	}
	k := sha256.Sum256([]byte("cmo-memory-v1:" + s.Cfg.MemoryKey))
	b, err := aes.NewCipher(k[:])
	if err != nil {
		return nil
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		return nil
	}
	return g
}

func (s *Server) seal(plain string) string {
	g := s.memAEAD()
	if g == nil {
		return plain
	}
	nonce := make([]byte, g.NonceSize())
	_, _ = rand.Read(nonce)
	return memSealedPrefix + base64.StdEncoding.EncodeToString(g.Seal(nonce, nonce, []byte(plain), nil))
}

func (s *Server) open(stored string) (string, error) {
	rest, ok := strings.CutPrefix(stored, memSealedPrefix)
	if !ok {
		return stored, nil
	}
	g := s.memAEAD()
	if g == nil {
		return "", errors.New("memory is sealed but CMO_MEMORY_KEY is not set")
	}
	b, err := base64.StdEncoding.DecodeString(rest)
	if err != nil || len(b) < g.NonceSize() {
		return "", errors.New("corrupt sealed memory")
	}
	p, err := g.Open(nil, b[:g.NonceSize()], b[g.NonceSize():], nil)
	if err != nil {
		return "", errors.New("memory could not be unsealed")
	}
	return string(p), nil
}

func (s *Server) openAll(ms []store.Memory) ([]store.Memory, error) {
	for i := range ms {
		c, err := s.open(ms[i].Content)
		if err != nil {
			return nil, err
		}
		ms[i].Content = c
	}
	return ms, nil
}

func contentHash(kind, content string) string {
	h := sha256.Sum256([]byte(kind + "\x00" + content))
	return hex.EncodeToString(h[:])
}

func (s *Server) bank(w http.ResponseWriter, r *http.Request) *store.MemoryBank {
	b, err := s.DB.Bank(r.Context(), userFrom(r).ID, r.PathValue("bank"))
	if err != nil {
		s.storeErr(w, err)
		return nil
	}
	return &b
}

func (s *Server) memErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrConflict):
		writeErr(w, http.StatusConflict, "conflict: the live memory changed")
	case errors.Is(err, store.ErrQuota):
		writeErr(w, http.StatusRequestEntityTooLarge, "artefact storage quota exceeded")
	default:
		s.storeErr(w, err)
	}
}

func (s *Server) listBanks(w http.ResponseWriter, r *http.Request) {
	bs, err := s.DB.Banks(r.Context(), userFrom(r).ID)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"banks": bs, "encrypted": s.Cfg.MemoryKey != ""})
}

func (s *Server) createBank(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name          string `json:"name"`
		RetentionDays int    `json:"retention_days"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !nameRe.MatchString(in.Name) || in.RetentionDays < 0 || in.RetentionDays > 3650 {
		writeErr(w, http.StatusBadRequest, "name must be 3-40 lowercase letters, digits or dashes; retention 0-3650 days")
		return
	}
	bs, err := s.DB.Banks(r.Context(), userFrom(r).ID)
	if err == nil && len(bs) >= 50 {
		writeErr(w, http.StatusConflict, "bank limit reached (50)")
		return
	}
	b, err := s.DB.CreateBank(r.Context(), userFrom(r).ID, in.Name, in.RetentionDays)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, b)
}

func (s *Server) patchBank(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	var in struct {
		RetentionDays int `json:"retention_days"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.RetentionDays < 0 || in.RetentionDays > 3650 {
		writeErr(w, http.StatusBadRequest, "retention must be 0-3650 days")
		return
	}
	if err := s.DB.SetBankRetention(r.Context(), b.ID, in.RetentionDays); err != nil {
		s.storeErr(w, err)
		return
	}
	b.RetentionDays = in.RetentionDays
	writeJSON(w, http.StatusOK, b)
}

func (s *Server) deleteBank(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	if r.URL.Query().Get("confirm") != b.Name {
		writeErr(w, http.StatusBadRequest, "confirm with ?confirm=<bank name>")
		return
	}
	if err := s.DB.DeleteBank(r.Context(), b.ID); err != nil {
		s.storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type memoryIn struct {
	Kind       string   `json:"kind"`
	Key        string   `json:"key"`
	Content    string   `json:"content"`
	Tags       []string `json:"tags"`
	Session    string   `json:"session"`
	TTLSeconds int64    `json:"ttl_seconds"`
	IfMatch    string   `json:"if_match"`
}

func validMemory(in memoryIn) string {
	switch {
	case !store.MemoryKinds[in.Kind]:
		return "kind must be one of fact, preference, decision, event, note, status, context"
	case strings.TrimSpace(in.Content) == "" || len(in.Content) > memMaxContent:
		return "content is required and at most 16 KiB"
	case in.Key != "" && !memKeyRe.MatchString(in.Key):
		return "invalid key"
	case in.Session != "" && !memSessRe.MatchString(in.Session):
		return "invalid session"
	case len(in.Tags) > 10:
		return "at most 10 tags"
	case in.TTLSeconds < 0 || in.TTLSeconds > memMaxTTL:
		return "ttl_seconds out of range"
	}
	for _, t := range in.Tags {
		if !memTagRe.MatchString(t) {
			return "invalid tag " + strconv.Quote(t)
		}
	}
	return ""
}

func (s *Server) toMemory(bankID string, in memoryIn) store.Memory {
	m := store.Memory{BankID: bankID, Kind: in.Kind, Key: in.Key, Content: s.seal(in.Content), Tags: strings.Join(in.Tags, ","), Session: in.Session, Hash: contentHash(in.Kind, in.Content)}
	if in.TTLSeconds > 0 {
		m.ExpiresAt = time.Now().Unix() + in.TTLSeconds
	}
	return m
}

func (s *Server) remember(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	var in memoryIn
	if !decode(w, r, &in) {
		return
	}
	if msg := validMemory(in); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	res, err := s.DB.Remember(r.Context(), s.toMemory(b.ID, in), in.IfMatch)
	if err != nil {
		s.memErr(w, err)
		return
	}
	res.Memory.Content = in.Content
	if res.Duplicate {
		if c, err := s.open(res.Memory.Content); err == nil {
			res.Memory.Content = c
		}
	}
	code := http.StatusCreated
	if res.Duplicate {
		code = http.StatusOK
	}
	writeJSON(w, code, res)
}

type scored struct {
	store.Memory
	Score float64 `json:"score,omitempty"`
}

// rank scores memories against a free-text query: every query term found in
// the key, tags or content counts, key and tag hits count double.
func rank(ms []store.Memory, q string, limit int) []scored {
	terms := strings.Fields(strings.ToLower(q))
	out := []scored{}
	for _, m := range ms {
		sc := 0.0
		if len(terms) > 0 {
			body, meta := strings.ToLower(m.Content), strings.ToLower(m.Key+" "+m.Tags+" "+m.Kind)
			for _, t := range terms {
				if strings.Contains(meta, t) {
					sc += 2
				}
				if strings.Contains(body, t) {
					sc++
				}
			}
			if sc == 0 {
				continue
			}
		}
		out = append(out, scored{m, sc})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].CreatedAt > out[j].CreatedAt
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func memQuery(r *http.Request) (store.MemoryQuery, string, int, string) {
	q := r.URL.Query()
	mq := store.MemoryQuery{Kind: q.Get("kind"), Session: q.Get("session"), Key: q.Get("key"), History: q.Get("history") == "true"}
	if mq.Kind != "" && !store.MemoryKinds[mq.Kind] {
		return mq, "", 0, "invalid kind"
	}
	if v := q.Get("as_of"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			return mq, "", 0, "as_of must be unix seconds"
		}
		mq.AsOf = n
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	return mq, q.Get("q"), limit, ""
}

func (s *Server) recall(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	mq, text, limit, bad := memQuery(r)
	if bad != "" {
		writeErr(w, http.StatusBadRequest, bad)
		return
	}
	tag := r.URL.Query().Get("tag")
	ms, err := s.DB.Memories(r.Context(), b.ID, mq)
	if err == nil {
		ms, err = s.openAll(ms)
	}
	if err != nil {
		s.storeErr(w, err)
		return
	}
	if tag != "" {
		kept := ms[:0]
		for _, m := range ms {
			if strings.Contains(","+m.Tags+",", ","+tag+",") {
				kept = append(kept, m)
			}
		}
		ms = kept
	}
	writeJSON(w, http.StatusOK, map[string]any{"memories": rank(ms, text, limit)})
}

func (s *Server) getMemory(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	m, err := s.DB.MemoryByID(r.Context(), b.ID, r.PathValue("mid"))
	if err == nil {
		m.Content, err = s.open(m.Content)
	}
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (s *Server) forget(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	if err := s.DB.Forget(r.Context(), b.ID, r.PathValue("mid")); err != nil {
		s.storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// brief is what an agent reads at the start of a session: the latest status
// snapshot, standing preferences, recent decisions and events, open locks.
func (s *Server) brief(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	sess := r.URL.Query().Get("session")
	if sess != "" && !memSessRe.MatchString(sess) {
		writeErr(w, http.StatusBadRequest, "invalid session")
		return
	}
	ms, err := s.DB.Memories(r.Context(), b.ID, store.MemoryQuery{})
	if err == nil {
		ms, err = s.openAll(ms)
	}
	if err != nil {
		s.storeErr(w, err)
		return
	}
	locks, _ := s.DB.Locks(r.Context(), b.ID)
	pick := func(kind string, n int, sessionScoped bool) []store.Memory {
		out := []store.Memory{}
		for _, m := range ms {
			if m.Kind == kind && (!sessionScoped || sess == "" || m.Session == sess) && len(out) < n {
				out = append(out, m)
			}
		}
		return out
	}
	var status *store.Memory
	if st := pick("status", 1, true); len(st) == 1 {
		status = &st[0]
	}
	counts := map[string]int{}
	for _, m := range ms {
		counts[m.Kind]++
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bank": b.Name, "session": sess, "generated_at": time.Now().Unix(),
		"status": status, "preferences": pick("preference", 20, false), "decisions": pick("decision", 10, true),
		"events": pick("event", 10, true), "context": pick("context", 10, true), "counts": counts, "locks": locks,
	})
}

// reflect reports on bank health without changing it: duplicates by content,
// keys that churn (frequent supersession), expired and superseded counts.
func (s *Server) reflect(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	all, err := s.DB.Memories(r.Context(), b.ID, store.MemoryQuery{History: true})
	if err != nil {
		s.storeErr(w, err)
		return
	}
	now := time.Now().Unix()
	live, superseded, expired := 0, 0, 0
	byHash := map[string][]string{}
	churn := map[string]int{}
	for _, m := range all {
		switch {
		case m.SupersededBy != "":
			superseded++
			if m.Key != "" {
				churn[m.Key]++
			}
		case m.ExpiresAt > 0 && m.ExpiresAt <= now:
			expired++
		default:
			live++
			byHash[m.Hash] = append(byHash[m.Hash], m.ID)
		}
	}
	dups := [][]string{}
	for _, ids := range byHash {
		if len(ids) > 1 {
			dups = append(dups, ids)
		}
	}
	type kc struct {
		Key       string `json:"key"`
		Revisions int    `json:"revisions"`
	}
	hot := []kc{}
	for k, n := range churn {
		if n >= 3 {
			hot = append(hot, kc{k, n + 1})
		}
	}
	sort.Slice(hot, func(i, j int) bool {
		return hot[i].Revisions > hot[j].Revisions || (hot[i].Revisions == hot[j].Revisions && hot[i].Key < hot[j].Key)
	})
	writeJSON(w, http.StatusOK, map[string]any{"live": live, "superseded": superseded, "expired": expired, "duplicates": dups, "churning_keys": hot, "retention_days": b.RetentionDays})
}

func (s *Server) sweepMemories(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	n, err := s.DB.SweepMemories(r.Context(), *b)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"removed": n})
}

func (s *Server) exportMemories(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	ms, err := s.DB.Memories(r.Context(), b.ID, store.MemoryQuery{})
	if err == nil {
		ms, err = s.openAll(ms)
	}
	if err != nil {
		s.storeErr(w, err)
		return
	}
	out := []memoryIn{}
	for i := len(ms) - 1; i >= 0; i-- { // oldest first so a re-import keeps order
		m := ms[i]
		in := memoryIn{Kind: m.Kind, Key: m.Key, Content: m.Content, Session: m.Session}
		if m.Tags != "" {
			in.Tags = strings.Split(m.Tags, ",")
		}
		if m.ExpiresAt > 0 {
			in.TTLSeconds = max(m.ExpiresAt-time.Now().Unix(), 1)
		}
		out = append(out, in)
	}
	w.Header().Set("Content-Disposition", "attachment; filename=\"memory-"+b.Name+".json\"")
	writeJSON(w, http.StatusOK, map[string]any{"format": "cmo-memory-v1", "bank": b.Name, "exported_at": time.Now().Unix(), "memories": out})
}

func (s *Server) importMemories(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	var in struct {
		Format   string     `json:"format"`
		Bank     string     `json:"bank"`
		Exported int64      `json:"exported_at"`
		Memories []memoryIn `json:"memories"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Format != "cmo-memory-v1" || len(in.Memories) > 2000 {
		writeErr(w, http.StatusBadRequest, "expected format cmo-memory-v1 with at most 2000 memories")
		return
	}
	for i, m := range in.Memories {
		m.IfMatch = ""
		if msg := validMemory(m); msg != "" {
			writeErr(w, http.StatusBadRequest, "memory "+strconv.Itoa(i)+": "+msg)
			return
		}
	}
	added, dup := 0, 0
	for _, m := range in.Memories {
		m.IfMatch = ""
		res, err := s.DB.Remember(r.Context(), s.toMemory(b.ID, m), "")
		if err != nil {
			s.memErr(w, err)
			return
		}
		if res.Duplicate {
			dup++
		} else {
			added++
		}
	}
	writeJSON(w, http.StatusOK, map[string]int{"added": added, "duplicates": dup})
}

func (s *Server) putArtifact(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	var in struct {
		Name string `json:"name"`
		MIME string `json:"mime"`
		Data string `json:"data_base64"`
	}
	if !decode(w, r, &in) {
		return
	}
	data, err := base64.StdEncoding.DecodeString(in.Data)
	if err != nil || len(data) == 0 || len(data) > artifactMax {
		writeErr(w, http.StatusBadRequest, "data_base64 must decode to 1 byte - 512 KiB")
		return
	}
	if in.MIME == "" {
		in.MIME = http.DetectContentType(data)
	}
	if in.Name == "" || len(in.Name) > 200 || strings.ContainsAny(in.Name, "/\\\x00") || len(in.MIME) > 100 {
		writeErr(w, http.StatusBadRequest, "invalid name or mime")
		return
	}
	sum := sha256.Sum256(data)
	a, created, err := s.DB.PutArtifact(r.Context(), store.Artifact{Hash: hex.EncodeToString(sum[:]), BankID: b.ID, Name: in.Name, MIME: in.MIME, Size: int64(len(data))}, data, artifactQuota)
	if err != nil {
		s.memErr(w, err)
		return
	}
	code := http.StatusOK
	if created {
		code = http.StatusCreated
	}
	writeJSON(w, code, a)
}

func (s *Server) listArtifacts(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	as, err := s.DB.Artifacts(r.Context(), b.ID)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"artifacts": as, "quota_bytes": artifactQuota, "max_bytes": artifactMax})
}

func (s *Server) getArtifact(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	h := r.PathValue("hash")
	if !hashRe.MatchString(h) {
		writeErr(w, http.StatusBadRequest, "invalid hash")
		return
	}
	a, data, err := s.DB.Artifact(r.Context(), b.ID, h)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	// Served as an attachment with a fixed type so stored bytes never render.
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", "attachment")
	w.Header().Set("X-Artifact-Mime", a.MIME)
	w.Header().Set("ETag", "\""+a.Hash+"\"")
	_, _ = w.Write(data)
}

func (s *Server) deleteArtifact(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	if err := s.DB.DeleteArtifact(r.Context(), b.ID, r.PathValue("hash")); err != nil {
		s.storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) saveCheckpoint(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !memKeyRe.MatchString(in.Name) {
		writeErr(w, http.StatusBadRequest, "invalid checkpoint name")
		return
	}
	c, err := s.DB.SaveCheckpoint(r.Context(), b.ID, in.Name)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) listCheckpoints(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	cs, err := s.DB.Checkpoints(r.Context(), b.ID)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"checkpoints": cs})
}

func (s *Server) restoreCheckpoint(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	restored, retired, err := s.DB.RestoreCheckpoint(r.Context(), b.ID, r.PathValue("cid"))
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"restored": restored, "retired": retired})
}

func (s *Server) acquireLock(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	var in struct {
		Owner      string `json:"owner"`
		Token      string `json:"token"`
		TTLSeconds int64  `json:"ttl_seconds"`
	}
	if !decode(w, r, &in) {
		return
	}
	name := r.PathValue("name")
	if !memKeyRe.MatchString(name) || !memSessRe.MatchString(in.Owner) || in.TTLSeconds < 1 || in.TTLSeconds > 3600 {
		writeErr(w, http.StatusBadRequest, "need a valid lock name, owner and ttl_seconds 1-3600")
		return
	}
	l, err := s.DB.AcquireLock(r.Context(), b.ID, name, in.Owner, in.Token, in.TTLSeconds)
	if errors.Is(err, store.ErrConflict) {
		writeErr(w, http.StatusConflict, "lock is held")
		return
	}
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, l)
}

func (s *Server) releaseLock(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	if err := s.DB.ReleaseLock(r.Context(), b.ID, r.PathValue("name"), r.URL.Query().Get("token")); err != nil {
		s.storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listLocks(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	ls, err := s.DB.Locks(r.Context(), b.ID)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"locks": ls})
}

// evaluate is the recall harness: each case is a query and the keys or ids
// that should come back; it reports hit rate and mean reciprocal rank.
func (s *Server) evaluate(w http.ResponseWriter, r *http.Request) {
	b := s.bank(w, r)
	if b == nil {
		return
	}
	var in struct {
		K     int `json:"k"`
		Cases []struct {
			Query  string   `json:"query"`
			Expect []string `json:"expect"`
		} `json:"cases"`
	}
	if !decode(w, r, &in) {
		return
	}
	if len(in.Cases) == 0 || len(in.Cases) > 200 {
		writeErr(w, http.StatusBadRequest, "1-200 cases")
		return
	}
	if in.K <= 0 || in.K > 50 {
		in.K = 5
	}
	ms, err := s.DB.Memories(r.Context(), b.ID, store.MemoryQuery{})
	if err == nil {
		ms, err = s.openAll(ms)
	}
	if err != nil {
		s.storeErr(w, err)
		return
	}
	type result struct {
		Query string `json:"query"`
		Hit   bool   `json:"hit"`
		Rank  int    `json:"rank,omitempty"`
	}
	results := []result{}
	hits, mrr := 0, 0.0
	for _, c := range in.Cases {
		want := map[string]bool{}
		for _, e := range c.Expect {
			want[e] = true
		}
		res := result{Query: c.Query}
		for i, m := range rank(ms, c.Query, in.K) {
			if want[m.ID] || (m.Key != "" && want[m.Key]) {
				res.Hit, res.Rank = true, i+1
				break
			}
		}
		if res.Hit {
			hits++
			mrr += 1 / float64(res.Rank)
		}
		results = append(results, res)
	}
	n := float64(len(in.Cases))
	writeJSON(w, http.StatusOK, map[string]any{"k": in.K, "hit_rate": float64(hits) / n, "mrr": mrr / n, "results": results})
}

// mcpTools describes the memory API as MCP-style tools so agent hosts can
// wire it without custom glue. Calls go to the listed method and path.
func (s *Server) mcpTools(w http.ResponseWriter, r *http.Request) {
	obj := func(props map[string]any, req ...string) map[string]any {
		return map[string]any{"type": "object", "properties": props, "required": req}
	}
	str := map[string]any{"type": "string"}
	tools := []map[string]any{
		{"name": "memory_remember", "description": "Store a typed memory; a memory with the same key supersedes the live one.", "method": "POST", "path": "/api/memory/banks/{bank}/memories",
			"input_schema": obj(map[string]any{"bank": str, "kind": map[string]any{"type": "string", "enum": []string{"fact", "preference", "decision", "event", "note", "status", "context"}}, "key": str, "content": str, "tags": map[string]any{"type": "array", "items": str}, "session": str, "ttl_seconds": map[string]any{"type": "integer"}}, "bank", "kind", "content")},
		{"name": "memory_recall", "description": "Search live memories (or as of a time) ranked by relevance.", "method": "GET", "path": "/api/memory/banks/{bank}/memories",
			"input_schema": obj(map[string]any{"bank": str, "q": str, "kind": str, "tag": str, "session": str, "as_of": map[string]any{"type": "integer"}, "limit": map[string]any{"type": "integer"}}, "bank")},
		{"name": "memory_brief", "description": "Session brief: latest status, preferences, decisions, events and open locks.", "method": "GET", "path": "/api/memory/banks/{bank}/brief",
			"input_schema": obj(map[string]any{"bank": str, "session": str}, "bank")},
		{"name": "memory_forget", "description": "Delete one memory permanently.", "method": "DELETE", "path": "/api/memory/banks/{bank}/memories/{id}",
			"input_schema": obj(map[string]any{"bank": str, "id": str}, "bank", "id")},
		{"name": "memory_lock", "description": "Take or extend a named lease so only one agent works on something.", "method": "POST", "path": "/api/memory/banks/{bank}/locks/{name}",
			"input_schema": obj(map[string]any{"bank": str, "name": str, "owner": str, "token": str, "ttl_seconds": map[string]any{"type": "integer"}}, "bank", "name", "owner", "ttl_seconds")},
	}
	writeJSON(w, http.StatusOK, map[string]any{"server": "cache-me-outside-memory", "auth": "Authorization: Bearer <API token>", "tools": tools})
}
