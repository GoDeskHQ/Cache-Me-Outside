package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync"
)

// ErrLeaseHeld is returned when another runner currently holds an active lease
// on the requested (namespace, key).
var ErrLeaseHeld = errors.New("lease held by another runner")

type BuildCacheEntry struct {
	ID             string   `json:"id"`
	UserID         string   `json:"user_id,omitempty"`
	Namespace      string   `json:"namespace"`
	Key            string   `json:"key"`
	Digest         string   `json:"digest"`
	SizeBytes      int64    `json:"size_bytes"`
	RunnerID       string   `json:"runner_id"`
	MachineID      string   `json:"machine_id"`
	StorageTier    string   `json:"storage_tier"`
	StorageURI     string   `json:"storage_uri"`
	Tags           []string `json:"tags"`
	HitCount       int64    `json:"hit_count"`
	TTLSeconds     int64    `json:"ttl_seconds"`
	ExpiresAt      int64    `json:"expires_at"`
	CreatedAt      int64    `json:"created_at"`
	UpdatedAt      int64    `json:"updated_at"`
	LastAccessedAt int64    `json:"last_accessed_at"`
}

type BuildCacheLease struct {
	ID         string `json:"id"`
	UserID     string `json:"user_id,omitempty"`
	Namespace  string `json:"namespace"`
	Key        string `json:"key"`
	RunnerID   string `json:"runner_id"`
	MachineID  string `json:"machine_id"`
	Purpose    string `json:"purpose"`
	AcquiredAt int64  `json:"acquired_at"`
	ExpiresAt  int64  `json:"expires_at"`
}

type BuildCacheEntryWithLease struct {
	Entry  BuildCacheEntry  `json:"entry"`
	Lease  *BuildCacheLease `json:"lease"`
	Leased bool             `json:"leased"`
}

type ListBuildCacheFilter struct {
	Namespace string
	Prefix    string
	Tier      string
	Limit     int
}

type EvictBuildCacheInput struct {
	Namespace        string
	Tier             string
	MaxBytes         *int64
	OlderThanSeconds int64
	DryRun           bool
}

type EvictionManifestItem struct {
	ID          string `json:"id"`
	Namespace   string `json:"namespace"`
	Key         string `json:"key"`
	Digest      string `json:"digest"`
	SizeBytes   int64  `json:"size_bytes"`
	RunnerID    string `json:"runner_id"`
	MachineID   string `json:"machine_id"`
	StorageTier string `json:"storage_tier"`
	StorageURI  string `json:"storage_uri"`
	Reason      string `json:"reason"`
}

type EvictBuildCacheResult struct {
	DryRun         bool                   `json:"dry_run"`
	EvictedCount   int                    `json:"evicted_count"`
	FreedBytes     int64                  `json:"freed_bytes"`
	RemainingCount int                    `json:"remaining_count"`
	RemainingBytes int64                  `json:"remaining_bytes"`
	SkippedLeased  int                    `json:"skipped_leased"`
	Manifest       []EvictionManifestItem `json:"manifest"`
}

type BuildCacheStats struct {
	EntriesTotal int64
	BytesTotal   int64
	ActiveLeases int64
}

var (
	bcSchemaMu   sync.Mutex
	bcSchemaDone = map[*sql.DB]bool{}
)

// ensureBuildCacheSchema lazily creates the portable SQLite/Postgres tables
// for the RailYard shared build-cache index without touching migrate.go.
func (d *DB) ensureBuildCacheSchema(ctx context.Context) error {
	bcSchemaMu.Lock()
	if bcSchemaDone[d.sql] {
		bcSchemaMu.Unlock()
		return nil
	}
	bcSchemaMu.Unlock()

	stmts := []string{
		`CREATE TABLE IF NOT EXISTS build_cache_entries (
			id               TEXT PRIMARY KEY,
			user_id          TEXT NOT NULL,
			namespace        TEXT NOT NULL,
			cache_key        TEXT NOT NULL,
			digest           TEXT NOT NULL,
			size_bytes       BIGINT NOT NULL DEFAULT 0,
			runner_id        TEXT NOT NULL DEFAULT '',
			machine_id       TEXT NOT NULL DEFAULT '',
			storage_tier     TEXT NOT NULL DEFAULT 'disk',
			storage_uri      TEXT NOT NULL DEFAULT '',
			tags_json        TEXT NOT NULL DEFAULT '[]',
			hit_count        BIGINT NOT NULL DEFAULT 0,
			ttl_seconds      BIGINT NOT NULL DEFAULT 0,
			expires_at       BIGINT NOT NULL DEFAULT 0,
			created_at       BIGINT NOT NULL,
			updated_at       BIGINT NOT NULL,
			last_accessed_at BIGINT NOT NULL,
			UNIQUE(user_id, namespace, cache_key)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_build_cache_entries_user_ns ON build_cache_entries(user_id, namespace)`,
		`CREATE INDEX IF NOT EXISTS idx_build_cache_entries_lru ON build_cache_entries(user_id, last_accessed_at)`,
		`CREATE INDEX IF NOT EXISTS idx_build_cache_entries_tier ON build_cache_entries(user_id, storage_tier)`,
		`CREATE TABLE IF NOT EXISTS build_cache_leases (
			id          TEXT PRIMARY KEY,
			user_id     TEXT NOT NULL,
			namespace   TEXT NOT NULL,
			cache_key   TEXT NOT NULL,
			runner_id   TEXT NOT NULL,
			machine_id  TEXT NOT NULL DEFAULT '',
			purpose     TEXT NOT NULL DEFAULT 'build',
			acquired_at BIGINT NOT NULL,
			expires_at  BIGINT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_build_cache_leases_key ON build_cache_leases(user_id, namespace, cache_key)`,
		`CREATE INDEX IF NOT EXISTS idx_build_cache_leases_exp ON build_cache_leases(expires_at)`,
	}

	bcSchemaMu.Lock()
	defer bcSchemaMu.Unlock()
	if bcSchemaDone[d.sql] {
		return nil
	}
	for _, s := range stmts {
		if _, err := d.sql.ExecContext(ctx, s); err != nil {
			return err
		}
	}
	bcSchemaDone[d.sql] = true
	return nil
}

func marshalTags(tags []string) string {
	if len(tags) == 0 {
		return "[]"
	}
	b, err := json.Marshal(tags)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func unmarshalTags(raw string) []string {
	var tags []string
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &tags)
	}
	if tags == nil {
		tags = []string{}
	}
	return tags
}

func scanBuildCacheEntry(scan func(...any) error) (BuildCacheEntry, error) {
	var e BuildCacheEntry
	var tagsRaw string
	err := scan(
		&e.ID, &e.UserID, &e.Namespace, &e.Key, &e.Digest, &e.SizeBytes,
		&e.RunnerID, &e.MachineID, &e.StorageTier, &e.StorageURI, &tagsRaw,
		&e.HitCount, &e.TTLSeconds, &e.ExpiresAt,
		&e.CreatedAt, &e.UpdatedAt, &e.LastAccessedAt,
	)
	if err != nil {
		return BuildCacheEntry{}, err
	}
	e.Tags = unmarshalTags(tagsRaw)
	return e, nil
}

func scanBuildCacheLease(scan func(...any) error) (BuildCacheLease, error) {
	var l BuildCacheLease
	err := scan(&l.ID, &l.UserID, &l.Namespace, &l.Key, &l.RunnerID, &l.MachineID, &l.Purpose, &l.AcquiredAt, &l.ExpiresAt)
	return l, err
}

// PutBuildCacheEntry registers or updates an artifact's metadata in the index.
func (d *DB) PutBuildCacheEntry(ctx context.Context, e BuildCacheEntry) (BuildCacheEntry, error) {
	if err := d.ensureBuildCacheSchema(ctx); err != nil {
		return BuildCacheEntry{}, err
	}
	now := d.unix()
	if e.ID == "" {
		e.ID = NewID()
	}
	if e.StorageTier == "" {
		e.StorageTier = "disk"
	}
	var expiresAt int64
	if e.TTLSeconds > 0 {
		expiresAt = now + e.TTLSeconds
	}
	tagsJSON := marshalTags(e.Tags)

	_, err := d.exec(ctx, `
		INSERT INTO build_cache_entries (
			id, user_id, namespace, cache_key, digest, size_bytes,
			runner_id, machine_id, storage_tier, storage_uri, tags_json,
			hit_count, ttl_seconds, expires_at, created_at, updated_at, last_accessed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id, namespace, cache_key) DO UPDATE SET
			digest           = excluded.digest,
			size_bytes       = excluded.size_bytes,
			runner_id        = excluded.runner_id,
			machine_id       = excluded.machine_id,
			storage_tier     = excluded.storage_tier,
			storage_uri      = excluded.storage_uri,
			tags_json        = excluded.tags_json,
			ttl_seconds      = excluded.ttl_seconds,
			expires_at       = excluded.expires_at,
			updated_at       = excluded.updated_at,
			last_accessed_at = excluded.last_accessed_at
	`,
		e.ID, e.UserID, e.Namespace, e.Key, e.Digest, e.SizeBytes,
		e.RunnerID, e.MachineID, e.StorageTier, e.StorageURI, tagsJSON,
		e.TTLSeconds, expiresAt, now, now, now,
	)
	if err != nil {
		return BuildCacheEntry{}, err
	}
	row := d.row(ctx, `
		SELECT id, user_id, namespace, cache_key, digest, size_bytes,
		       runner_id, machine_id, storage_tier, storage_uri, tags_json,
		       hit_count, ttl_seconds, expires_at, created_at, updated_at, last_accessed_at
		FROM build_cache_entries
		WHERE user_id = ? AND namespace = ? AND cache_key = ?
	`, e.UserID, e.Namespace, e.Key)
	return scanBuildCacheEntry(row.Scan)
}

// GetBuildCacheEntry looks up an artifact by (userID, namespace, key), records
// a hit (incrementing hit_count and updating last_accessed_at), and returns any
// active lease on the key.
func (d *DB) GetBuildCacheEntry(ctx context.Context, userID, namespace, key string) (BuildCacheEntry, *BuildCacheLease, error) {
	if err := d.ensureBuildCacheSchema(ctx); err != nil {
		return BuildCacheEntry{}, nil, err
	}
	now := d.unix()
	var entry BuildCacheEntry
	var lease *BuildCacheLease

	err := d.Tx(ctx, func(tx *Tx) error {
		row := tx.row(ctx, `
			SELECT id, user_id, namespace, cache_key, digest, size_bytes,
			       runner_id, machine_id, storage_tier, storage_uri, tags_json,
			       hit_count, ttl_seconds, expires_at, created_at, updated_at, last_accessed_at
			FROM build_cache_entries
			WHERE user_id = ? AND namespace = ? AND cache_key = ?
		`, userID, namespace, key)
		e, err := scanBuildCacheEntry(row.Scan)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if e.ExpiresAt > 0 && e.ExpiresAt <= now {
			_, _ = tx.exec(ctx, `DELETE FROM build_cache_entries WHERE id = ?`, e.ID)
			return ErrNotFound
		}
		e.HitCount++
		e.LastAccessedAt = now
		if _, err := tx.exec(ctx, `UPDATE build_cache_entries SET hit_count = ?, last_accessed_at = ? WHERE id = ?`, e.HitCount, now, e.ID); err != nil {
			return err
		}
		entry = e

		lrow := tx.row(ctx, `
			SELECT id, user_id, namespace, cache_key, runner_id, machine_id, purpose, acquired_at, expires_at
			FROM build_cache_leases
			WHERE user_id = ? AND namespace = ? AND cache_key = ? AND expires_at > ?
			ORDER BY expires_at DESC LIMIT 1
		`, userID, namespace, key, now)
		if l, lerr := scanBuildCacheLease(lrow.Scan); lerr == nil {
			lease = &l
		}
		return nil
	})
	return entry, lease, err
}

// ListBuildCacheEntries returns non-expired entries matching the filter along
// with any active lease on each entry.
func (d *DB) ListBuildCacheEntries(ctx context.Context, userID string, f ListBuildCacheFilter) ([]BuildCacheEntryWithLease, error) {
	if err := d.ensureBuildCacheSchema(ctx); err != nil {
		return nil, err
	}
	now := d.unix()
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 200
	}

	var conds []string
	var args []any
	conds = append(conds, "user_id = ?", "(expires_at = 0 OR expires_at > ?)")
	args = append(args, userID, now)
	if f.Namespace != "" {
		conds = append(conds, "namespace = ?")
		args = append(args, f.Namespace)
	}
	if f.Tier != "" {
		conds = append(conds, "storage_tier = ?")
		args = append(args, f.Tier)
	}

	q := `
		SELECT id, user_id, namespace, cache_key, digest, size_bytes,
		       runner_id, machine_id, storage_tier, storage_uri, tags_json,
		       hit_count, ttl_seconds, expires_at, created_at, updated_at, last_accessed_at
		FROM build_cache_entries
		WHERE ` + strings.Join(conds, " AND ") + ` ORDER BY last_accessed_at DESC, id ASC`

	rows, err := d.query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []BuildCacheEntry
	for rows.Next() {
		e, err := scanBuildCacheEntry(rows.Scan)
		if err != nil {
			return nil, err
		}
		if f.Prefix != "" && !strings.HasPrefix(e.Key, f.Prefix) {
			continue
		}
		entries = append(entries, e)
		if len(entries) >= limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	leases, err := d.activeLeaseMap(ctx, userID, now)
	if err != nil {
		return nil, err
	}
	out := make([]BuildCacheEntryWithLease, 0, len(entries))
	for _, e := range entries {
		l := leases[leaseKey(e.Namespace, e.Key)]
		out = append(out, BuildCacheEntryWithLease{
			Entry:  e,
			Lease:  l,
			Leased: l != nil,
		})
	}
	return out, nil
}

func leaseKey(ns, key string) string { return ns + "\x00" + key }

func (d *DB) activeLeaseMap(ctx context.Context, userID string, now int64) (map[string]*BuildCacheLease, error) {
	rows, err := d.query(ctx, `
		SELECT id, user_id, namespace, cache_key, runner_id, machine_id, purpose, acquired_at, expires_at
		FROM build_cache_leases
		WHERE user_id = ? AND expires_at > ?
	`, userID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]*BuildCacheLease{}
	for rows.Next() {
		l, err := scanBuildCacheLease(rows.Scan)
		if err != nil {
			return nil, err
		}
		lc := l
		k := leaseKey(l.Namespace, l.Key)
		if prev, ok := m[k]; !ok || lc.ExpiresAt > prev.ExpiresAt {
			m[k] = &lc
		}
	}
	return m, rows.Err()
}

// AcquireBuildCacheLease grants a short-lived write/build lease for a key.
// Expired leases are cleaned up atomically. If another runner holds an active
// lease, it returns that active lease alongside ErrLeaseHeld. If the same
// runner already holds the lease, its expiration is renewed.
func (d *DB) AcquireBuildCacheLease(ctx context.Context, in BuildCacheLease, ttlSeconds int64) (BuildCacheLease, bool, error) {
	if err := d.ensureBuildCacheSchema(ctx); err != nil {
		return BuildCacheLease{}, false, err
	}
	if ttlSeconds <= 0 {
		ttlSeconds = 300
	}
	if in.Purpose == "" {
		in.Purpose = "build"
	}
	now := d.unix()
	exp := now + ttlSeconds

	var out BuildCacheLease
	var renewed bool
	err := d.Tx(ctx, func(tx *Tx) error {
		if _, err := tx.exec(ctx, `DELETE FROM build_cache_leases WHERE user_id = ? AND namespace = ? AND cache_key = ? AND expires_at <= ?`,
			in.UserID, in.Namespace, in.Key, now); err != nil {
			return err
		}
		row := tx.row(ctx, `
			SELECT id, user_id, namespace, cache_key, runner_id, machine_id, purpose, acquired_at, expires_at
			FROM build_cache_leases
			WHERE user_id = ? AND namespace = ? AND cache_key = ? AND expires_at > ?
			ORDER BY expires_at DESC LIMIT 1
		`, in.UserID, in.Namespace, in.Key, now)
		existing, err := scanBuildCacheLease(row.Scan)
		if err == nil {
			if existing.RunnerID != in.RunnerID {
				out = existing
				return ErrLeaseHeld
			}
			// Same runner: renew the active lease.
			existing.ExpiresAt = exp
			if in.MachineID != "" {
				existing.MachineID = in.MachineID
			}
			if _, err := tx.exec(ctx, `UPDATE build_cache_leases SET expires_at = ?, machine_id = ? WHERE id = ?`,
				existing.ExpiresAt, existing.MachineID, existing.ID); err != nil {
				return err
			}
			out = existing
			renewed = true
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		in.ID = NewID()
		in.AcquiredAt = now
		in.ExpiresAt = exp
		_, err = tx.exec(ctx, `
			INSERT INTO build_cache_leases (id, user_id, namespace, cache_key, runner_id, machine_id, purpose, acquired_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, in.ID, in.UserID, in.Namespace, in.Key, in.RunnerID, in.MachineID, in.Purpose, in.AcquiredAt, in.ExpiresAt)
		if err != nil {
			return err
		}
		out = in
		return nil
	})
	return out, renewed, err
}

// ReleaseBuildCacheLease releases a lease by ID for the given user. If runnerID
// is non-empty, it must match the lease holder.
func (d *DB) ReleaseBuildCacheLease(ctx context.Context, userID, leaseID, runnerID string) error {
	if err := d.ensureBuildCacheSchema(ctx); err != nil {
		return err
	}
	var res sql.Result
	var err error
	if runnerID != "" {
		res, err = d.exec(ctx, `DELETE FROM build_cache_leases WHERE id = ? AND user_id = ? AND runner_id = ?`, leaseID, userID, runnerID)
	} else {
		res, err = d.exec(ctx, `DELETE FROM build_cache_leases WHERE id = ? AND user_id = ?`, leaseID, userID)
	}
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// EvictBuildCacheEntries performs coordinated LRU, age, TTL, and size-cap
// eviction while strictly protecting entries that currently have an active
// lease. When DryRun is true, no rows are deleted and the exact eviction
// manifest is returned.
func (d *DB) EvictBuildCacheEntries(ctx context.Context, userID string, in EvictBuildCacheInput) (EvictBuildCacheResult, error) {
	if err := d.ensureBuildCacheSchema(ctx); err != nil {
		return EvictBuildCacheResult{}, err
	}
	now := d.unix()

	var conds []string
	var args []any
	conds = append(conds, "user_id = ?")
	args = append(args, userID)
	if in.Namespace != "" {
		conds = append(conds, "namespace = ?")
		args = append(args, in.Namespace)
	}
	if in.Tier != "" {
		conds = append(conds, "storage_tier = ?")
		args = append(args, in.Tier)
	}

	q := `
		SELECT id, user_id, namespace, cache_key, digest, size_bytes,
		       runner_id, machine_id, storage_tier, storage_uri, tags_json,
		       hit_count, ttl_seconds, expires_at, created_at, updated_at, last_accessed_at
		FROM build_cache_entries
		WHERE ` + strings.Join(conds, " AND ") + ` ORDER BY last_accessed_at ASC, created_at ASC, id ASC`

	rows, err := d.query(ctx, q, args...)
	if err != nil {
		return EvictBuildCacheResult{}, err
	}
	var all []BuildCacheEntry
	for rows.Next() {
		e, err := scanBuildCacheEntry(rows.Scan)
		if err != nil {
			rows.Close()
			return EvictBuildCacheResult{}, err
		}
		all = append(all, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return EvictBuildCacheResult{}, err
	}

	leases, err := d.activeLeaseMap(ctx, userID, now)
	if err != nil {
		return EvictBuildCacheResult{}, err
	}

	res := EvictBuildCacheResult{
		DryRun:   in.DryRun,
		Manifest: []EvictionManifestItem{},
	}
	evictSet := map[string]string{} // id -> reason
	var remaining []BuildCacheEntry
	var remainingBytes int64
	skippedLeased := map[string]bool{}

	ageCutoff := int64(0)
	if in.OlderThanSeconds > 0 {
		ageCutoff = now - in.OlderThanSeconds
	}

	for _, e := range all {
		leased := leases[leaseKey(e.Namespace, e.Key)] != nil
		reason := ""
		if e.ExpiresAt > 0 && e.ExpiresAt <= now {
			reason = "expired"
		} else if ageCutoff > 0 && e.LastAccessedAt < ageCutoff {
			reason = "age"
		}
		if reason != "" {
			if leased {
				skippedLeased[e.ID] = true
				remaining = append(remaining, e)
				remainingBytes += e.SizeBytes
			} else {
				evictSet[e.ID] = reason
			}
			continue
		}
		remaining = append(remaining, e)
		remainingBytes += e.SizeBytes
	}

	if in.MaxBytes != nil && remainingBytes > *in.MaxBytes {
		var kept []BuildCacheEntry
		for _, e := range remaining {
			if remainingBytes <= *in.MaxBytes {
				kept = append(kept, e)
				continue
			}
			if leases[leaseKey(e.Namespace, e.Key)] != nil {
				skippedLeased[e.ID] = true
				kept = append(kept, e)
				continue
			}
			evictSet[e.ID] = "size_cap"
			remainingBytes -= e.SizeBytes
		}
		remaining = kept
	}

	for _, e := range all {
		reason, ok := evictSet[e.ID]
		if !ok {
			continue
		}
		res.Manifest = append(res.Manifest, EvictionManifestItem{
			ID:          e.ID,
			Namespace:   e.Namespace,
			Key:         e.Key,
			Digest:      e.Digest,
			SizeBytes:   e.SizeBytes,
			RunnerID:    e.RunnerID,
			MachineID:   e.MachineID,
			StorageTier: e.StorageTier,
			StorageURI:  e.StorageURI,
			Reason:      reason,
		})
		res.EvictedCount++
		res.FreedBytes += e.SizeBytes
	}
	res.RemainingCount = len(remaining)
	res.RemainingBytes = remainingBytes
	res.SkippedLeased = len(skippedLeased)

	if !in.DryRun && len(res.Manifest) > 0 {
		err = d.Tx(ctx, func(tx *Tx) error {
			for _, item := range res.Manifest {
				if _, err := tx.exec(ctx, `DELETE FROM build_cache_entries WHERE id = ? AND user_id = ?`, item.ID, userID); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return EvictBuildCacheResult{}, err
		}
	}
	return res, nil
}

// BuildCacheStats returns aggregate counts for Prometheus exposition.
func (d *DB) BuildCacheStats(ctx context.Context) (BuildCacheStats, error) {
	if err := d.ensureBuildCacheSchema(ctx); err != nil {
		return BuildCacheStats{}, err
	}
	now := d.unix()
	var st BuildCacheStats
	if err := d.row(ctx, `SELECT COUNT(*), COALESCE(SUM(size_bytes), 0) FROM build_cache_entries WHERE expires_at = 0 OR expires_at > ?`, now).
		Scan(&st.EntriesTotal, &st.BytesTotal); err != nil {
		return BuildCacheStats{}, err
	}
	if err := d.row(ctx, `SELECT COUNT(*) FROM build_cache_leases WHERE expires_at > ?`, now).
		Scan(&st.ActiveLeases); err != nil {
		return BuildCacheStats{}, err
	}
	return st, nil
}
