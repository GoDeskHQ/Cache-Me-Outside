package store

import (
	"context"
	"strings"
	"time"
)

// AuditEntry is one append-only audit log record. There is deliberately no
// update or delete method: the log is evidence (SOC 2 CC6/CC7).
type AuditEntry struct {
	ID         string `json:"id"`
	At         int64  `json:"at"`
	ActorID    string `json:"actor_id,omitempty"`
	ActorEmail string `json:"actor_email,omitempty"`
	Action     string `json:"action"`
	Target     string `json:"target,omitempty"`
	Result     string `json:"result"`
	IP         string `json:"ip,omitempty"`
	Detail     string `json:"detail,omitempty"`
}

type AuditFilter struct {
	Action string // exact action, or a prefix ending in "." (e.g. "auth.")
	Actor  string // actor email
	Owner  *User  // when set, only entries this user performed or that name their email
	Before int64  // unix seconds; 0 = now
	Limit  int
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func (d *DB) Audit(ctx context.Context, e AuditEntry) error {
	if e.ID == "" {
		e.ID = NewID()
	}
	if e.At == 0 {
		e.At = time.Now().Unix()
	}
	if e.Result == "" {
		e.Result = "ok"
	}
	_, err := d.exec(ctx, "INSERT INTO audit_log (id, at, actor_id, actor_email, action, target, result, ip, detail) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		e.ID, e.At, clip(e.ActorID, 64), clip(e.ActorEmail, 320), clip(e.Action, 64), clip(e.Target, 256), clip(e.Result, 32), clip(e.IP, 64), clip(e.Detail, 2048))
	return err
}

func (d *DB) ListAudit(ctx context.Context, f AuditFilter) ([]AuditEntry, error) {
	q := "SELECT id, at, actor_id, actor_email, action, target, result, ip, detail FROM audit_log WHERE at <= ?"
	before := f.Before
	if before <= 0 {
		before = time.Now().Unix() + 1
	}
	args := []any{before}
	if f.Action != "" {
		if strings.HasSuffix(f.Action, ".") {
			q += " AND action LIKE ?"
			args = append(args, strings.NewReplacer("%", "", "_", "").Replace(f.Action)+"%")
		} else {
			q += " AND action = ?"
			args = append(args, f.Action)
		}
	}
	if f.Actor != "" {
		q += " AND actor_email = ?"
		args = append(args, f.Actor)
	}
	if f.Owner != nil {
		q += " AND (actor_id = ? OR actor_email = ?)"
		args = append(args, f.Owner.ID, f.Owner.Email)
	}
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	q += " ORDER BY at DESC, id DESC LIMIT ?"
	args = append(args, f.Limit)
	rows, err := d.query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.ID, &e.At, &e.ActorID, &e.ActorEmail, &e.Action, &e.Target, &e.Result, &e.IP, &e.Detail); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// MetricsSnapshot holds the gauges exported on the metrics endpoint.
type MetricsSnapshot struct {
	Users         int64
	Admins        int64
	Instances     map[string]int64
	FreshObserved int64
	AuditEvents   int64
}

func (d *DB) Metrics(ctx context.Context, freshAfter time.Duration) (MetricsSnapshot, error) {
	m := MetricsSnapshot{}
	if err := d.row(ctx, "SELECT COUNT(*) FROM users").Scan(&m.Users); err != nil {
		return m, err
	}
	if err := d.row(ctx, "SELECT COUNT(*) FROM users WHERE role = 'admin'").Scan(&m.Admins); err != nil {
		return m, err
	}
	counts, err := d.InstanceCounts(ctx)
	if err != nil {
		return m, err
	}
	m.Instances = counts
	if err := d.row(ctx, "SELECT COUNT(*) FROM instance_observed WHERE updated_at >= ?", time.Now().Add(-freshAfter).Unix()).Scan(&m.FreshObserved); err != nil {
		return m, err
	}
	if err := d.row(ctx, "SELECT COUNT(*) FROM audit_log").Scan(&m.AuditEvents); err != nil {
		return m, err
	}
	return m, nil
}
