package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Snapshot is a requested or completed point-in-time save of one instance.
// cmod records the request; the node agent hosting the instance triggers the
// save (BGSAVE) and reports the outcome.
type Snapshot struct {
	ID          string `json:"id"`
	InstanceID  string `json:"instance_id"`
	Status      string `json:"status"` // requested, started, completed, failed
	RequestedBy string `json:"-"`
	Node        string `json:"node,omitempty"`
	Detail      string `json:"detail,omitempty"`
	RequestedAt int64  `json:"requested_at"`
	UpdatedAt   int64  `json:"updated_at"`
}

const snapCols = "id, instance_id, status, requested_by, node, detail, requested_at, updated_at"

func scanSnap(s interface{ Scan(...any) error }) (Snapshot, error) {
	var x Snapshot
	err := s.Scan(&x.ID, &x.InstanceID, &x.Status, &x.RequestedBy, &x.Node, &x.Detail, &x.RequestedAt, &x.UpdatedAt)
	return x, err
}

// RequestSnapshot records a request. Only one request may be open per
// instance; a second one returns ErrConflict.
func (d *DB) RequestSnapshot(ctx context.Context, instanceID, userID string) (Snapshot, error) {
	now := time.Now().Unix()
	s := Snapshot{ID: NewID(), InstanceID: instanceID, Status: "requested", RequestedBy: userID, RequestedAt: now, UpdatedAt: now}
	err := d.Tx(ctx, func(x *Tx) error {
		var n int
		if err := x.row(ctx, "SELECT COUNT(*) FROM instance_snapshots WHERE instance_id = ? AND status IN ('requested', 'started')", instanceID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return ErrConflict
		}
		_, err := x.exec(ctx, "INSERT INTO instance_snapshots ("+snapCols+") VALUES (?, ?, ?, ?, '', '', ?, ?)", s.ID, s.InstanceID, s.Status, s.RequestedBy, s.RequestedAt, s.UpdatedAt)
		return err
	})
	return s, err
}

func (d *DB) Snapshots(ctx context.Context, instanceID string, limit int) ([]Snapshot, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := d.query(ctx, "SELECT "+snapCols+" FROM instance_snapshots WHERE instance_id = ? ORDER BY requested_at DESC, id DESC LIMIT ?", instanceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Snapshot{}
	for rows.Next() {
		s, err := scanSnap(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// PendingSnapshots lists requests the agents still have to act on.
func (d *DB) PendingSnapshots(ctx context.Context) ([]Snapshot, error) {
	rows, err := d.query(ctx, "SELECT "+snapCols+" FROM instance_snapshots WHERE status = 'requested' ORDER BY requested_at")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Snapshot{}
	for rows.Next() {
		s, err := scanSnap(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

var snapNext = map[string][]string{"requested": {"started", "completed", "failed"}, "started": {"completed", "failed"}}

// ReportSnapshot moves a snapshot forward; finished snapshots never change.
func (d *DB) ReportSnapshot(ctx context.Context, id, node, status, detail string) (Snapshot, error) {
	var out Snapshot
	err := d.Tx(ctx, func(x *Tx) error {
		s, err := scanSnap(x.row(ctx, "SELECT "+snapCols+" FROM instance_snapshots WHERE id = ?", id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		ok := false
		for _, n := range snapNext[s.Status] {
			ok = ok || n == status
		}
		if !ok {
			return ErrConflict
		}
		s.Status, s.Node, s.Detail, s.UpdatedAt = status, node, clip(detail, 512), time.Now().Unix()
		_, err = x.exec(ctx, "UPDATE instance_snapshots SET status = ?, node = ?, detail = ?, updated_at = ? WHERE id = ?", s.Status, s.Node, s.Detail, s.UpdatedAt, s.ID)
		out = s
		return err
	})
	return out, err
}
