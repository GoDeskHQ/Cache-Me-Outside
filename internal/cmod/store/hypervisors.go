package store

import (
	"context"
	"database/sql"
	"errors"
)

// Hypervisor is a user's optional hypervisor API integration. SecretSealed is
// sealed by the API layer and never leaves the server.
type Hypervisor struct {
	ID           string `json:"id"`
	UserID       string `json:"-"`
	Kind         string `json:"kind"`
	Name         string `json:"name"`
	BaseURL      string `json:"base_url"`
	User         string `json:"user"`
	SecretSealed string `json:"-"`
	VerifyTLS    bool   `json:"verify_tls"`
	MatchTag     string `json:"match_tag"`
	LastStatus   string `json:"last_status"`
	LastError    string `json:"last_error"`
	LastChecked  int64  `json:"last_checked"`
	CreatedAt    int64  `json:"created_at"`
	OwnerEmail   string `json:"owner_email,omitempty"`
}

const hvCols = "h.id, h.user_id, h.kind, h.name, h.base_url, h.auth_user, h.secret_sealed, h.verify_tls, h.match_tag, h.last_status, h.last_error, h.last_checked, h.created_at"

func scanHV(sc interface{ Scan(...any) error }, extra ...any) (Hypervisor, error) {
	var h Hypervisor
	var v int
	err := sc.Scan(append([]any{&h.ID, &h.UserID, &h.Kind, &h.Name, &h.BaseURL, &h.User, &h.SecretSealed, &v, &h.MatchTag, &h.LastStatus, &h.LastError, &h.LastChecked, &h.CreatedAt}, extra...)...)
	h.VerifyTLS = v == 1
	return h, err
}

func (d *DB) CreateHypervisor(ctx context.Context, h *Hypervisor) error {
	h.ID, h.CreatedAt = NewID(), d.unix()
	_, err := d.exec(ctx, "INSERT INTO hypervisors (id, user_id, kind, name, base_url, auth_user, secret_sealed, verify_tls, match_tag, last_status, last_error, last_checked, created_at) VALUES (?,?,?,?,?,?,?,?,?,'','',0,?)",
		h.ID, h.UserID, h.Kind, h.Name, h.BaseURL, h.User, h.SecretSealed, b2i(h.VerifyTLS), h.MatchTag, h.CreatedAt)
	return err
}

func (d *DB) Hypervisors(ctx context.Context, userID string) ([]Hypervisor, error) {
	rows, err := d.query(ctx, "SELECT "+hvCols+" FROM hypervisors h WHERE h.user_id = ? ORDER BY h.created_at", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Hypervisor{}
	for rows.Next() {
		h, err := scanHV(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// AllHypervisors is the admin view (no secrets leave the store layer's caller).
func (d *DB) AllHypervisors(ctx context.Context) ([]Hypervisor, error) {
	rows, err := d.query(ctx, "SELECT "+hvCols+", u.email FROM hypervisors h JOIN users u ON u.id = h.user_id ORDER BY h.created_at")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Hypervisor{}
	for rows.Next() {
		var email string
		h, err := scanHV(rows, &email)
		if err != nil {
			return nil, err
		}
		h.OwnerEmail, h.SecretSealed = email, ""
		out = append(out, h)
	}
	return out, rows.Err()
}

func (d *DB) Hypervisor(ctx context.Context, userID, id string) (*Hypervisor, error) {
	h, err := scanHV(d.row(ctx, "SELECT "+hvCols+" FROM hypervisors h WHERE h.user_id = ? AND h.id = ?", userID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &h, err
}

func (d *DB) DeleteHypervisor(ctx context.Context, userID, id string) error {
	r, err := d.exec(ctx, "DELETE FROM hypervisors WHERE user_id = ? AND id = ?", userID, id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (d *DB) SetHypervisorStatus(ctx context.Context, id, status, errText string) error {
	_, err := d.exec(ctx, "UPDATE hypervisors SET last_status = ?, last_error = ?, last_checked = ? WHERE id = ?", status, errText, d.unix(), id)
	return err
}
