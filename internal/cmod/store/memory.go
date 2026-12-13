package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"time"
)

// Agent memory service. Banks belong to one user. Memories are typed,
// optionally keyed (a new memory with the same key supersedes the live one),
// can expire, and keep their history so recall can ask "as of" a time.
// Content is stored as given; the API seals it before it gets here.

type MemoryBank struct {
	ID            string `json:"id"`
	UserID        string `json:"-"`
	Name          string `json:"name"`
	RetentionDays int    `json:"retention_days"`
	CreatedAt     int64  `json:"created_at"`
}

type Memory struct {
	ID           string `json:"id"`
	BankID       string `json:"bank_id"`
	Kind         string `json:"kind"`
	Key          string `json:"key,omitempty"`
	Content      string `json:"content"`
	Tags         string `json:"tags,omitempty"`
	Session      string `json:"session,omitempty"`
	Hash         string `json:"hash"`
	CreatedAt    int64  `json:"created_at"`
	ExpiresAt    int64  `json:"expires_at,omitempty"`
	SupersededBy string `json:"superseded_by,omitempty"`
	SupersededAt int64  `json:"superseded_at,omitempty"`
}

// MemoryKinds is the closed set of memory types.
var MemoryKinds = map[string]bool{"fact": true, "preference": true, "decision": true, "event": true, "note": true, "status": true, "context": true}

const bankCols = "id, user_id, name, retention_days, created_at"
const memCols = "id, bank_id, kind, key, content, tags, session, hash, created_at, expires_at, superseded_by, superseded_at"

func scanBank(s interface{ Scan(...any) error }) (MemoryBank, error) {
	var b MemoryBank
	err := s.Scan(&b.ID, &b.UserID, &b.Name, &b.RetentionDays, &b.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return b, ErrNotFound
	}
	return b, err
}

func scanMem(s interface{ Scan(...any) error }) (Memory, error) {
	var m Memory
	err := s.Scan(&m.ID, &m.BankID, &m.Kind, &m.Key, &m.Content, &m.Tags, &m.Session, &m.Hash, &m.CreatedAt, &m.ExpiresAt, &m.SupersededBy, &m.SupersededAt)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	return m, err
}

func (d *DB) CreateBank(ctx context.Context, userID, name string, retentionDays int) (MemoryBank, error) {
	b := MemoryBank{ID: NewID(), UserID: userID, Name: name, RetentionDays: retentionDays, CreatedAt: time.Now().Unix()}
	_, err := d.exec(ctx, "INSERT INTO memory_banks ("+bankCols+") VALUES (?, ?, ?, ?, ?)", b.ID, b.UserID, b.Name, b.RetentionDays, b.CreatedAt)
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "unique") {
		return b, ErrConflict
	}
	return b, err
}

func (d *DB) Banks(ctx context.Context, userID string) ([]MemoryBank, error) {
	rows, err := d.query(ctx, "SELECT "+bankCols+" FROM memory_banks WHERE user_id = ? ORDER BY name", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MemoryBank{}
	for rows.Next() {
		b, err := scanBank(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// Bank returns a bank by id or name, only for its owner.
func (d *DB) Bank(ctx context.Context, userID, ref string) (MemoryBank, error) {
	return scanBank(d.row(ctx, "SELECT "+bankCols+" FROM memory_banks WHERE user_id = ? AND (id = ? OR name = ?)", userID, ref, ref))
}

func (d *DB) SetBankRetention(ctx context.Context, bankID string, days int) error {
	_, err := d.exec(ctx, "UPDATE memory_banks SET retention_days = ? WHERE id = ?", days, bankID)
	return err
}

func (d *DB) DeleteBank(ctx context.Context, bankID string) error {
	return d.Tx(ctx, func(x *Tx) error {
		for _, q := range []string{"DELETE FROM memories WHERE bank_id = ?", "DELETE FROM memory_artifacts WHERE bank_id = ?", "DELETE FROM memory_checkpoints WHERE bank_id = ?", "DELETE FROM memory_locks WHERE bank_id = ?", "DELETE FROM memory_banks WHERE id = ?"} {
			if _, err := x.exec(ctx, q, bankID); err != nil {
				return err
			}
		}
		return nil
	})
}

// RememberResult says what a write did.
type RememberResult struct {
	Memory     Memory `json:"memory"`
	Superseded string `json:"superseded,omitempty"`
	Duplicate  bool   `json:"duplicate"`
}

// Remember stores a memory. With a key, the live memory under that key is
// superseded; identical content (same hash) is a no-op that returns the live
// one (unkeyed memories dedupe on content too). ifMatch, when set, must name the live memory or ErrConflict is
// returned (optimistic concurrency between agents).
func (d *DB) Remember(ctx context.Context, m Memory, ifMatch string) (RememberResult, error) {
	var res RememberResult
	now := time.Now().Unix()
	err := d.Tx(ctx, func(x *Tx) error {
		var live Memory
		if m.Key != "" {
			var err error
			live, err = scanMem(x.row(ctx, "SELECT "+memCols+" FROM memories WHERE bank_id = ? AND key = ? AND superseded_by = '' AND (expires_at = 0 OR expires_at > ?) ORDER BY created_at DESC LIMIT 1", m.BankID, m.Key, now))
			if err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
		}
		if m.Key == "" { // unkeyed: identical live content is a duplicate
			same, err := scanMem(x.row(ctx, "SELECT "+memCols+" FROM memories WHERE bank_id = ? AND key = '' AND hash = ? AND kind = ? AND superseded_by = '' AND (expires_at = 0 OR expires_at > ?) LIMIT 1", m.BankID, m.Hash, m.Kind, now))
			if err == nil {
				res = RememberResult{Memory: same, Duplicate: true}
				return nil
			} else if !errors.Is(err, ErrNotFound) {
				return err
			}
		}
		if ifMatch != "" && live.ID != ifMatch {
			return ErrConflict
		}
		if live.ID != "" && live.Hash == m.Hash && live.Kind == m.Kind {
			res = RememberResult{Memory: live, Duplicate: true}
			return nil
		}
		m.ID, m.CreatedAt = NewID(), now
		if _, err := x.exec(ctx, "INSERT INTO memories ("+memCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', 0)", m.ID, m.BankID, m.Kind, m.Key, m.Content, m.Tags, m.Session, m.Hash, m.CreatedAt, m.ExpiresAt); err != nil {
			return err
		}
		if live.ID != "" {
			if _, err := x.exec(ctx, "UPDATE memories SET superseded_by = ?, superseded_at = ? WHERE id = ?", m.ID, now, live.ID); err != nil {
				return err
			}
			res.Superseded = live.ID
		}
		res.Memory = m
		return nil
	})
	return res, err
}

// MemoryQuery selects memories. AsOf (unix seconds) returns what was live at
// that moment; History includes superseded and expired ones.
type MemoryQuery struct {
	Kind, Session, Key string
	AsOf               int64
	History            bool
	Limit              int
}

func (d *DB) Memories(ctx context.Context, bankID string, q MemoryQuery) ([]Memory, error) {
	sqlq := "SELECT " + memCols + " FROM memories WHERE bank_id = ?"
	args := []any{bankID}
	if q.Kind != "" {
		sqlq += " AND kind = ?"
		args = append(args, q.Kind)
	}
	if q.Session != "" {
		sqlq += " AND session = ?"
		args = append(args, q.Session)
	}
	if q.Key != "" {
		sqlq += " AND key = ?"
		args = append(args, q.Key)
	}
	switch {
	case q.AsOf > 0:
		sqlq += " AND created_at <= ? AND (superseded_at = 0 OR superseded_at > ?) AND (expires_at = 0 OR expires_at > ?)"
		args = append(args, q.AsOf, q.AsOf, q.AsOf)
	case !q.History:
		sqlq += " AND superseded_by = '' AND (expires_at = 0 OR expires_at > ?)"
		args = append(args, time.Now().Unix())
	}
	if q.Limit <= 0 || q.Limit > 5000 {
		q.Limit = 5000
	}
	sqlq += " ORDER BY created_at DESC, id DESC LIMIT ?"
	args = append(args, q.Limit)
	rows, err := d.query(ctx, sqlq, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Memory{}
	for rows.Next() {
		m, err := scanMem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (d *DB) MemoryByID(ctx context.Context, bankID, id string) (Memory, error) {
	return scanMem(d.row(ctx, "SELECT "+memCols+" FROM memories WHERE bank_id = ? AND id = ?", bankID, id))
}

// Forget deletes a memory outright (the right to be forgotten beats history).
func (d *DB) Forget(ctx context.Context, bankID, id string) error {
	r, err := d.exec(ctx, "DELETE FROM memories WHERE bank_id = ? AND id = ?", bankID, id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SweepMemories removes expired memories and, when the bank has a retention
// period, superseded memories older than it. It returns how many went.
func (d *DB) SweepMemories(ctx context.Context, b MemoryBank) (int64, error) {
	now := time.Now().Unix()
	r, err := d.exec(ctx, "DELETE FROM memories WHERE bank_id = ? AND expires_at > 0 AND expires_at <= ?", b.ID, now)
	if err != nil {
		return 0, err
	}
	n, _ := r.RowsAffected()
	if b.RetentionDays > 0 {
		r, err = d.exec(ctx, "DELETE FROM memories WHERE bank_id = ? AND superseded_at > 0 AND superseded_at <= ?", b.ID, now-int64(b.RetentionDays)*86400)
		if err != nil {
			return n, err
		}
		m, _ := r.RowsAffected()
		n += m
	}
	_, _ = d.exec(ctx, "DELETE FROM memory_locks WHERE bank_id = ? AND expires_at <= ?", b.ID, now)
	return n, nil
}

// ---- Content-addressed artefacts ----

type Artifact struct {
	Hash      string `json:"hash"`
	BankID    string `json:"-"`
	Name      string `json:"name"`
	MIME      string `json:"mime"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"created_at"`
}

// PutArtifact stores data under its SHA-256; storing the same bytes twice is
// a no-op that returns the first record.
func (d *DB) PutArtifact(ctx context.Context, a Artifact, data []byte, quota int64) (Artifact, bool, error) {
	created := false
	err := d.Tx(ctx, func(x *Tx) error {
		var n int
		if err := x.row(ctx, "SELECT COUNT(*) FROM memory_artifacts WHERE bank_id = ? AND hash = ?", a.BankID, a.Hash).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return x.row(ctx, "SELECT name, mime, size, created_at FROM memory_artifacts WHERE bank_id = ? AND hash = ?", a.BankID, a.Hash).Scan(&a.Name, &a.MIME, &a.Size, &a.CreatedAt)
		}
		var used int64
		if err := x.row(ctx, "SELECT COALESCE(SUM(size), 0) FROM memory_artifacts WHERE bank_id = ?", a.BankID).Scan(&used); err != nil {
			return err
		}
		if used+a.Size > quota {
			return ErrQuota
		}
		a.CreatedAt, created = time.Now().Unix(), true
		_, err := x.exec(ctx, "INSERT INTO memory_artifacts (bank_id, hash, name, mime, size, data, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)", a.BankID, a.Hash, a.Name, a.MIME, a.Size, base64.StdEncoding.EncodeToString(data), a.CreatedAt)
		return err
	})
	return a, created, err
}

var ErrQuota = errors.New("storage quota exceeded")

func (d *DB) Artifacts(ctx context.Context, bankID string) ([]Artifact, error) {
	rows, err := d.query(ctx, "SELECT hash, name, mime, size, created_at FROM memory_artifacts WHERE bank_id = ? ORDER BY created_at DESC", bankID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Artifact{}
	for rows.Next() {
		var a Artifact
		if err := rows.Scan(&a.Hash, &a.Name, &a.MIME, &a.Size, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (d *DB) Artifact(ctx context.Context, bankID, hash string) (Artifact, []byte, error) {
	a := Artifact{Hash: hash, BankID: bankID}
	var enc string
	err := d.row(ctx, "SELECT name, mime, size, created_at, data FROM memory_artifacts WHERE bank_id = ? AND hash = ?", bankID, hash).Scan(&a.Name, &a.MIME, &a.Size, &a.CreatedAt, &enc)
	if errors.Is(err, sql.ErrNoRows) {
		return a, nil, ErrNotFound
	}
	if err != nil {
		return a, nil, err
	}
	data, err := base64.StdEncoding.DecodeString(enc)
	return a, data, err
}

func (d *DB) DeleteArtifact(ctx context.Context, bankID, hash string) error {
	r, err := d.exec(ctx, "DELETE FROM memory_artifacts WHERE bank_id = ? AND hash = ?", bankID, hash)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- Checkpoints ----

type Checkpoint struct {
	ID        string `json:"id"`
	BankID    string `json:"-"`
	Name      string `json:"name"`
	Count     int    `json:"count"`
	CreatedAt int64  `json:"created_at"`
}

// SaveCheckpoint records a named point in time. Restore brings back exactly
// the memories that were live then (as new memories) and supersedes the rest.
func (d *DB) SaveCheckpoint(ctx context.Context, bankID, name string) (Checkpoint, error) {
	c := Checkpoint{ID: NewID(), BankID: bankID, Name: name, CreatedAt: time.Now().Unix()}
	live, err := d.Memories(ctx, bankID, MemoryQuery{})
	if err != nil {
		return c, err
	}
	c.Count = len(live)
	_, err = d.exec(ctx, "INSERT INTO memory_checkpoints (id, bank_id, name, count, created_at) VALUES (?, ?, ?, ?, ?)", c.ID, c.BankID, c.Name, c.Count, c.CreatedAt)
	return c, err
}

func (d *DB) Checkpoints(ctx context.Context, bankID string) ([]Checkpoint, error) {
	rows, err := d.query(ctx, "SELECT id, bank_id, name, count, created_at FROM memory_checkpoints WHERE bank_id = ? ORDER BY created_at DESC, id DESC", bankID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Checkpoint{}
	for rows.Next() {
		var c Checkpoint
		if err := rows.Scan(&c.ID, &c.BankID, &c.Name, &c.Count, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// RestoreCheckpoint makes the live set equal to the set live at the
// checkpoint. Memories that were live then and still are stay untouched.
func (d *DB) RestoreCheckpoint(ctx context.Context, bankID, id string) (restored, retired int, err error) {
	var at int64
	if err := d.row(ctx, "SELECT created_at FROM memory_checkpoints WHERE bank_id = ? AND id = ?", bankID, id).Scan(&at); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, 0, ErrNotFound
		}
		return 0, 0, err
	}
	then, err := d.Memories(ctx, bankID, MemoryQuery{AsOf: at})
	if err != nil {
		return 0, 0, err
	}
	now, err := d.Memories(ctx, bankID, MemoryQuery{})
	if err != nil {
		return 0, 0, err
	}
	keep := map[string]bool{}
	for _, m := range then {
		keep[m.ID] = true
	}
	liveNow := map[string]bool{}
	ts := time.Now().Unix()
	err = d.Tx(ctx, func(x *Tx) error {
		for _, m := range now {
			liveNow[m.ID] = true
			if !keep[m.ID] {
				if _, err := x.exec(ctx, "UPDATE memories SET superseded_by = 'restore:' || ?, superseded_at = ? WHERE id = ?", id, ts, m.ID); err != nil {
					return err
				}
				retired++
			}
		}
		for _, m := range then {
			if liveNow[m.ID] {
				continue
			}
			if _, err := x.exec(ctx, "INSERT INTO memories ("+memCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, '', 0)", NewID(), bankID, m.Kind, m.Key, m.Content, m.Tags, m.Session, m.Hash, ts); err != nil {
				return err
			}
			restored++
		}
		return nil
	})
	return restored, retired, err
}

// ---- Locks ----

type MemoryLock struct {
	Name      string `json:"name"`
	Owner     string `json:"owner"`
	Token     string `json:"token,omitempty"`
	ExpiresAt int64  `json:"expires_at"`
}

// AcquireLock takes a named lease for ttl seconds. Re-acquiring with the same
// token extends it; anyone else gets ErrConflict until it expires.
func (d *DB) AcquireLock(ctx context.Context, bankID, name, owner, token string, ttl int64) (MemoryLock, error) {
	now := time.Now().Unix()
	l := MemoryLock{Name: name, Owner: owner, ExpiresAt: now + ttl}
	err := d.Tx(ctx, func(x *Tx) error {
		var curTok string
		var exp int64
		err := x.row(ctx, "SELECT token, expires_at FROM memory_locks WHERE bank_id = ? AND name = ?", bankID, name).Scan(&curTok, &exp)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		case exp > now && (token == "" || token != curTok):
			return ErrConflict
		}
		if token == "" || token != curTok {
			token = NewID()
		}
		l.Token = token
		_, err = x.exec(ctx, "INSERT INTO memory_locks (bank_id, name, owner, token, expires_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT (bank_id, name) DO UPDATE SET owner = excluded.owner, token = excluded.token, expires_at = excluded.expires_at", bankID, name, owner, token, l.ExpiresAt)
		return err
	})
	return l, err
}

func (d *DB) ReleaseLock(ctx context.Context, bankID, name, token string) error {
	r, err := d.exec(ctx, "DELETE FROM memory_locks WHERE bank_id = ? AND name = ? AND token = ?", bankID, name, token)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (d *DB) Locks(ctx context.Context, bankID string) ([]MemoryLock, error) {
	rows, err := d.query(ctx, "SELECT name, owner, expires_at FROM memory_locks WHERE bank_id = ? AND expires_at > ? ORDER BY name", bankID, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MemoryLock{}
	for rows.Next() {
		var l MemoryLock
		if err := rows.Scan(&l.Name, &l.Owner, &l.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
