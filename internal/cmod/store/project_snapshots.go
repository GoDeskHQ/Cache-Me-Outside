package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
)

// ProjectSnapshot caches live status for a project (open PRs, last green
// commit, live version, health, and custom metadata) with a TTL and freshness
// stamp. Stale entries remain readable with Stale=true until refreshed or
// deleted.
type ProjectSnapshot struct {
	UserID              string          `json:"-"`
	Project             string          `json:"project"`
	OpenPRs             int             `json:"open_prs"`
	LastGreenCommit     string          `json:"last_green_commit,omitempty"`
	LiveVersion         string          `json:"live_version,omitempty"`
	Health              string          `json:"health"`
	Metadata            json.RawMessage `json:"metadata,omitempty"`
	TTLSeconds          int64           `json:"ttl_seconds"`
	UpdatedAt           int64           `json:"updated_at"`
	ExpiresAt           int64           `json:"expires_at"`
	FreshnessAgeSeconds int64           `json:"freshness_age_seconds"`
	Stale               bool            `json:"stale"`
}

const projectSnapCols = "user_id, project, open_prs, last_green_commit, live_version, health, metadata_json, ttl_seconds, updated_at, expires_at"

var projectSnapSchemaInit sync.Map // *DB -> struct{}

func (d *DB) ensureProjectSnapshotsSchema(ctx context.Context) error {
	if _, ok := projectSnapSchemaInit.Load(d); ok {
		return nil
	}
	stmts := []string{
		"CREATE TABLE IF NOT EXISTS project_snapshots (" +
			"user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, " +
			"project TEXT NOT NULL, " +
			"open_prs INTEGER NOT NULL DEFAULT 0, " +
			"last_green_commit TEXT NOT NULL DEFAULT '', " +
			"live_version TEXT NOT NULL DEFAULT '', " +
			"health TEXT NOT NULL DEFAULT 'unknown', " +
			"metadata_json TEXT NOT NULL DEFAULT '{}', " +
			"ttl_seconds BIGINT NOT NULL DEFAULT 300, " +
			"updated_at BIGINT NOT NULL, " +
			"expires_at BIGINT NOT NULL, " +
			"PRIMARY KEY (user_id, project))",
		"CREATE INDEX IF NOT EXISTS project_snapshots_project ON project_snapshots(project)",
	}
	for _, stmt := range stmts {
		if _, err := d.exec(ctx, stmt); err != nil {
			return err
		}
	}
	projectSnapSchemaInit.Store(d, struct{}{})
	return nil
}

func scanProjectSnapshot(s interface{ Scan(...any) error }, now int64) (ProjectSnapshot, error) {
	var p ProjectSnapshot
	var meta string
	err := s.Scan(
		&p.UserID, &p.Project, &p.OpenPRs, &p.LastGreenCommit,
		&p.LiveVersion, &p.Health, &meta, &p.TTLSeconds,
		&p.UpdatedAt, &p.ExpiresAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	if meta == "" {
		meta = "{}"
	}
	p.Metadata = json.RawMessage(meta)
	if age := now - p.UpdatedAt; age > 0 {
		p.FreshnessAgeSeconds = age
	}
	p.Stale = now >= p.ExpiresAt
	return p, nil
}

// PutProjectSnapshot creates or updates the cached status snapshot for a project.
func (d *DB) PutProjectSnapshot(ctx context.Context, userID string, snap ProjectSnapshot) (ProjectSnapshot, error) {
	if err := d.ensureProjectSnapshotsSchema(ctx); err != nil {
		return ProjectSnapshot{}, err
	}
	now := d.unix()
	if snap.TTLSeconds <= 0 {
		snap.TTLSeconds = 300
	}
	if snap.Health == "" {
		snap.Health = "unknown"
	}
	meta := "{}"
	if len(snap.Metadata) > 0 {
		meta = string(snap.Metadata)
	}
	snap.UserID = userID
	snap.UpdatedAt = now
	snap.ExpiresAt = now + snap.TTLSeconds
	snap.FreshnessAgeSeconds = 0
	snap.Stale = false
	snap.Metadata = json.RawMessage(meta)

	_, err := d.exec(ctx,
		"INSERT INTO project_snapshots ("+projectSnapCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) "+
			"ON CONFLICT(user_id, project) DO UPDATE SET "+
			"open_prs = excluded.open_prs, "+
			"last_green_commit = excluded.last_green_commit, "+
			"live_version = excluded.live_version, "+
			"health = excluded.health, "+
			"metadata_json = excluded.metadata_json, "+
			"ttl_seconds = excluded.ttl_seconds, "+
			"updated_at = excluded.updated_at, "+
			"expires_at = excluded.expires_at",
		snap.UserID, snap.Project, snap.OpenPRs, snap.LastGreenCommit,
		snap.LiveVersion, snap.Health, meta, snap.TTLSeconds,
		snap.UpdatedAt, snap.ExpiresAt,
	)
	if err != nil {
		return ProjectSnapshot{}, err
	}
	return snap, nil
}

// GetProjectSnapshot returns the snapshot for a single project owned by userID.
func (d *DB) GetProjectSnapshot(ctx context.Context, userID, project string) (ProjectSnapshot, error) {
	if err := d.ensureProjectSnapshotsSchema(ctx); err != nil {
		return ProjectSnapshot{}, err
	}
	return scanProjectSnapshot(
		d.row(ctx, "SELECT "+projectSnapCols+" FROM project_snapshots WHERE user_id = ? AND project = ?", userID, project),
		d.unix(),
	)
}

// ListProjectSnapshots returns all snapshots owned by userID ordered by project name.
func (d *DB) ListProjectSnapshots(ctx context.Context, userID string) ([]ProjectSnapshot, error) {
	if err := d.ensureProjectSnapshotsSchema(ctx); err != nil {
		return nil, err
	}
	now := d.unix()
	rows, err := d.query(ctx, "SELECT "+projectSnapCols+" FROM project_snapshots WHERE user_id = ? ORDER BY project", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProjectSnapshot{}
	for rows.Next() {
		p, err := scanProjectSnapshot(rows, now)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeleteProjectSnapshot deletes one project snapshot owned by userID.
func (d *DB) DeleteProjectSnapshot(ctx context.Context, userID, project string) error {
	if err := d.ensureProjectSnapshotsSchema(ctx); err != nil {
		return err
	}
	res, err := d.exec(ctx, "DELETE FROM project_snapshots WHERE user_id = ? AND project = ?", userID, project)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// InvalidateProjectSnapshot marks a user's project snapshot stale immediately.
func (d *DB) InvalidateProjectSnapshot(ctx context.Context, userID, project string) (ProjectSnapshot, error) {
	if err := d.ensureProjectSnapshotsSchema(ctx); err != nil {
		return ProjectSnapshot{}, err
	}
	now := d.unix()
	res, err := d.exec(ctx, "UPDATE project_snapshots SET expires_at = ? WHERE user_id = ? AND project = ?", now-1, userID, project)
	if err != nil {
		return ProjectSnapshot{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ProjectSnapshot{}, ErrNotFound
	}
	return d.GetProjectSnapshot(ctx, userID, project)
}

// InvalidateProjectSnapshotsByProject marks all cached snapshots matching
// project stale immediately (used by signed webhook invalidation).
func (d *DB) InvalidateProjectSnapshotsByProject(ctx context.Context, project string) (int64, error) {
	if err := d.ensureProjectSnapshotsSchema(ctx); err != nil {
		return 0, err
	}
	now := d.unix()
	res, err := d.exec(ctx, "UPDATE project_snapshots SET expires_at = ? WHERE project = ?", now-1, project)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// CountProjectSnapshots returns total and stale project snapshot counts across
// all users for Prometheus gauges.
func (d *DB) CountProjectSnapshots(ctx context.Context) (total int64, stale int64, err error) {
	if err := d.ensureProjectSnapshotsSchema(ctx); err != nil {
		return 0, 0, err
	}
	now := d.unix()
	if err := d.row(ctx, "SELECT COUNT(*) FROM project_snapshots").Scan(&total); err != nil {
		return 0, 0, err
	}
	if err := d.row(ctx, "SELECT COUNT(*) FROM project_snapshots WHERE expires_at <= ?", now).Scan(&stale); err != nil {
		return 0, 0, err
	}
	return total, stale, nil
}

// UpdateMemoryContent replaces the stored (sealed) content of a memory row in
// place. Used during key rotation without creating supersession history.
func (d *DB) UpdateMemoryContent(ctx context.Context, bankID, memID, content string) error {
	res, err := d.exec(ctx, "UPDATE memories SET content = ? WHERE bank_id = ? AND id = ?", content, bankID, memID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
