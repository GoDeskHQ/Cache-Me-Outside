package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Analytics: no IP, no cookie, no user id. Only path, day, a coarse viewport
// and a normalized click position (0-1000 on each axis).

type Event struct {
	Kind   string
	Path   string
	VW, VH int
	X, Y   *int
}

func (d *DB) AddEvent(ctx context.Context, e Event) error {
	now := d.Now().UTC()
	_, err := d.exec(ctx, "INSERT INTO analytics_events (id, kind, path, day, vw, vh, x_milli, y_milli, created_at) VALUES (?,?,?,?,?,?,?,?,?)",
		NewID(), e.Kind, e.Path, now.Format("2006-01-02"), e.VW, e.VH, e.X, e.Y, now.Unix())
	return err
}

type HeatCell struct {
	Col   int   `json:"col"`
	Row   int   `json:"row"`
	Count int64 `json:"count"`
}

type Heatmap struct {
	Path      string     `json:"path"`
	From      string     `json:"from"`
	To        string     `json:"to"`
	Grid      int        `json:"grid"`
	Pageviews int64      `json:"pageviews"`
	Clicks    int64      `json:"clicks"`
	Cells     []HeatCell `json:"cells"`
	Routes    []RouteHit `json:"routes"`
}

type RouteHit struct {
	Path      string `json:"path"`
	Pageviews int64  `json:"pageviews"`
}

// Heatmap aggregates clicks into a grid x grid matrix. vw>0 limits to one
// viewport bucket.
func (d *DB) Heatmap(ctx context.Context, path, from, to string, vw, grid int) (*Heatmap, error) {
	h := &Heatmap{Path: path, From: from, To: to, Grid: grid, Cells: []HeatCell{}, Routes: []RouteHit{}}
	vwq, args := "", []any{from, to}
	if vw > 0 {
		vwq = " AND vw = ?"
		args = append(args, vw)
	}
	rows, err := d.query(ctx, "SELECT path, COUNT(*) FROM analytics_events WHERE kind = 'pageview' AND day >= ? AND day <= ?"+vwq+" GROUP BY path ORDER BY COUNT(*) DESC LIMIT 50", args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r RouteHit
		if err := rows.Scan(&r.Path, &r.Pageviews); err != nil {
			rows.Close()
			return nil, err
		}
		if r.Path == path {
			h.Pageviews = r.Pageviews
		}
		h.Routes = append(h.Routes, r)
	}
	rows.Close()
	pargs := append([]any{path}, args...)
	rows, err = d.query(ctx, "SELECT x_milli, y_milli FROM analytics_events WHERE kind = 'click' AND path = ? AND day >= ? AND day <= ?"+vwq, pargs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[[2]int]int64{}
	for rows.Next() {
		var x, y sql.NullInt64
		if err := rows.Scan(&x, &y); err != nil {
			return nil, err
		}
		if !x.Valid || !y.Valid {
			continue
		}
		c := int(x.Int64) * grid / 1001
		r := int(y.Int64) * grid / 1001
		counts[[2]int{c, r}]++
		h.Clicks++
	}
	for r := 0; r < grid; r++ {
		for c := 0; c < grid; c++ {
			if n := counts[[2]int{c, r}]; n > 0 {
				h.Cells = append(h.Cells, HeatCell{Col: c, Row: r, Count: n})
			}
		}
	}
	return h, rows.Err()
}

// CRM

var LeadStatuses = []string{"new", "contacted", "qualified", "won", "lost"}

type Lead struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Email      string     `json:"email"`
	Company    string     `json:"company"`
	Message    string     `json:"message"`
	Source     string     `json:"source"`
	Status     string     `json:"status"`
	SMSConsent bool       `json:"sms_consent"`
	CreatedAt  int64      `json:"created_at"`
	UpdatedAt  int64      `json:"updated_at"`
	DeletedAt  *int64     `json:"deleted_at,omitempty"`
	Notes      []LeadNote `json:"notes,omitempty"`
}

type LeadNote struct {
	ID        string `json:"id"`
	AuthorID  string `json:"author_id"`
	Body      string `json:"body"`
	CreatedAt int64  `json:"created_at"`
}

const leadCols = "id, name, email, company, message, source, status, sms_consent, created_at, updated_at, deleted_at"

func scanLead(s interface{ Scan(...any) error }) (*Lead, error) {
	var l Lead
	var sc int
	var del sql.NullInt64
	if err := s.Scan(&l.ID, &l.Name, &l.Email, &l.Company, &l.Message, &l.Source, &l.Status, &sc, &l.CreatedAt, &l.UpdatedAt, &del); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	l.SMSConsent, l.DeletedAt = sc == 1, nullInt(del)
	return &l, nil
}

func (d *DB) CreateLead(ctx context.Context, l *Lead) error {
	l.ID, l.CreatedAt, l.UpdatedAt, l.Status = NewID(), d.unix(), d.unix(), "new"
	if l.Source == "" {
		l.Source = "contact-form"
	}
	_, err := d.exec(ctx, "INSERT INTO leads ("+leadCols+") VALUES (?,?,?,?,?,?,?,?,?,?,NULL)",
		l.ID, l.Name, l.Email, l.Company, l.Message, l.Source, l.Status, b2i(l.SMSConsent), l.CreatedAt, l.UpdatedAt)
	return err
}

func (d *DB) Leads(ctx context.Context, status string, includeDeleted bool) ([]Lead, error) {
	q, args := "SELECT "+leadCols+" FROM leads WHERE 1=1", []any{}
	if status != "" {
		q += " AND status = ?"
		args = append(args, status)
	}
	if !includeDeleted {
		q += " AND deleted_at IS NULL"
	}
	rows, err := d.query(ctx, q+" ORDER BY created_at DESC", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Lead{}
	for rows.Next() {
		l, err := scanLead(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *l)
	}
	return out, rows.Err()
}

func (d *DB) Lead(ctx context.Context, id string) (*Lead, error) {
	l, err := scanLead(d.row(ctx, "SELECT "+leadCols+" FROM leads WHERE id = ?", id))
	if err != nil {
		return nil, err
	}
	rows, err := d.query(ctx, "SELECT id, author_id, body, created_at FROM lead_notes WHERE lead_id = ? ORDER BY created_at", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	l.Notes = []LeadNote{}
	for rows.Next() {
		var n LeadNote
		if err := rows.Scan(&n.ID, &n.AuthorID, &n.Body, &n.CreatedAt); err != nil {
			return nil, err
		}
		l.Notes = append(l.Notes, n)
	}
	return l, rows.Err()
}

func (d *DB) SetLeadStatus(ctx context.Context, id, status string) error {
	r, err := d.exec(ctx, "UPDATE leads SET status = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL", status, d.unix(), id)
	return affected(r, err)
}

func (d *DB) AddLeadNote(ctx context.Context, leadID, author, body string) error {
	if _, err := d.Lead(ctx, leadID); err != nil {
		return err
	}
	_, err := d.exec(ctx, "INSERT INTO lead_notes (id, lead_id, author_id, body, created_at) VALUES (?,?,?,?,?)", NewID(), leadID, author, body, d.unix())
	return err
}

// SoftDeleteLead hides a lead; RestoreLead undoes it.
func (d *DB) SoftDeleteLead(ctx context.Context, id string) error {
	r, err := d.exec(ctx, "UPDATE leads SET deleted_at = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL", d.unix(), d.unix(), id)
	return affected(r, err)
}
func (d *DB) RestoreLead(ctx context.Context, id string) error {
	r, err := d.exec(ctx, "UPDATE leads SET deleted_at = NULL, updated_at = ? WHERE id = ? AND deleted_at IS NOT NULL", d.unix(), id)
	return affected(r, err)
}

// Nodes

type Node struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Healthy  bool   `json:"healthy"`
	LastSeen int64  `json:"last_seen"`
	Stale    bool   `json:"stale"`
	// Platform is the agent's host report: hypervisor, container, memory, advice.
	Platform json.RawMessage `json:"platform,omitempty"`
	// Disk is the agent's host persistence filesystem headroom report.
	Disk json.RawMessage `json:"disk,omitempty"`
	// SettlingUntil holds alarms for the node after a live migration or pause.
	SettlingUntil int64 `json:"settling_until,omitempty"`
	Settling      bool  `json:"settling"`
	LastStunMs    int64 `json:"last_stun_ms,omitempty"`
}

func (d *DB) Heartbeat(ctx context.Context, n Node) error {
	_, err := d.exec(ctx, "INSERT INTO nodes (name, version, healthy, last_seen, platform, disk, settling_until, last_stun_ms) VALUES (?,?,?,?,?,?,?,?) ON CONFLICT (name) DO UPDATE SET version = excluded.version, healthy = excluded.healthy, last_seen = excluded.last_seen, platform = CASE WHEN excluded.platform = '' THEN nodes.platform ELSE excluded.platform END, disk = CASE WHEN excluded.disk = '' THEN nodes.disk ELSE excluded.disk END, settling_until = CASE WHEN excluded.settling_until > nodes.settling_until THEN excluded.settling_until ELSE nodes.settling_until END, last_stun_ms = CASE WHEN excluded.last_stun_ms > 0 THEN excluded.last_stun_ms ELSE nodes.last_stun_ms END",
		n.Name, n.Version, b2i(n.Healthy), d.unix(), string(n.Platform), string(n.Disk), n.SettlingUntil, n.LastStunMs)
	return err
}

func (d *DB) Nodes(ctx context.Context, staleAfter time.Duration) ([]Node, error) {
	rows, err := d.query(ctx, "SELECT name, version, healthy, last_seen, platform, disk, settling_until, last_stun_ms FROM nodes ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Node{}
	for rows.Next() {
		var n Node
		var h int
		var p, dk string
		if err := rows.Scan(&n.Name, &n.Version, &h, &n.LastSeen, &p, &dk, &n.SettlingUntil, &n.LastStunMs); err != nil {
			return nil, err
		}
		if p != "" {
			n.Platform = json.RawMessage(p)
		}
		if dk != "" {
			n.Disk = json.RawMessage(dk)
		}
		n.Settling = n.SettlingUntil > d.unix()
		n.Healthy = h == 1
		n.Stale = d.unix()-n.LastSeen > int64(staleAfter.Seconds())
		out = append(out, n)
	}
	return out, rows.Err()
}

// InstanceCounts returns instance totals by status across all users.
func (d *DB) InstanceCounts(ctx context.Context) (map[string]int64, error) {
	rows, err := d.query(ctx, "SELECT status, COUNT(*) FROM instances GROUP BY status")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var s string
		var n int64
		if err := rows.Scan(&s, &n); err != nil {
			return nil, err
		}
		out[s] = n
	}
	return out, rows.Err()
}
