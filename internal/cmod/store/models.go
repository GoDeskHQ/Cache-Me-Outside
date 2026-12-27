package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

type User struct {
	ID            string `json:"id"`
	Email         string `json:"email"`
	PasswordHash  string `json:"-"`
	Role          string `json:"role"`
	EmailVerified bool   `json:"email_verified"`
	TwoFA         bool   `json:"two_factor_enabled"`
	SMSConsent    bool   `json:"sms_consent"`
	SMSConsentAt  *int64 `json:"sms_consent_at,omitempty"`
	SMSConsentIP  string `json:"-"`
	Phone         string `json:"phone,omitempty"`
	Disabled      bool   `json:"disabled"`
	CreatedAt     int64  `json:"created_at"`
}

const userCols = "id, email, password_hash, role, email_verified, twofa_enabled, sms_consent, sms_consent_at, sms_consent_ip, phone, disabled, created_at"

func scanUser(s interface{ Scan(...any) error }) (*User, error) {
	var u User
	var ev, tf, sc, dis int
	var at sql.NullInt64
	if err := s.Scan(&u.ID, &u.Email, &u.PasswordHash, &u.Role, &ev, &tf, &sc, &at, &u.SMSConsentIP, &u.Phone, &dis, &u.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	u.EmailVerified, u.TwoFA, u.SMSConsent, u.Disabled = ev == 1, tf == 1, sc == 1, dis == 1
	u.SMSConsentAt = nullInt(at)
	return &u, nil
}

func (d *DB) CreateUser(ctx context.Context, u *User) error {
	u.ID, u.CreatedAt = NewID(), d.unix()
	var at any
	if u.SMSConsent {
		at = u.CreatedAt
		u.SMSConsentAt = &u.CreatedAt
	}
	_, err := d.exec(ctx, "INSERT INTO users ("+userCols+") VALUES (?,?,?,?,?,?,?,?,?,?,?,?)",
		u.ID, u.Email, u.PasswordHash, u.Role, b2i(u.EmailVerified), b2i(u.TwoFA), b2i(u.SMSConsent), at, u.SMSConsentIP, u.Phone, 0, u.CreatedAt)
	if isUnique(err) {
		return ErrConflict
	}
	return err
}

func (d *DB) UserByEmail(ctx context.Context, email string) (*User, error) {
	return scanUser(d.row(ctx, "SELECT "+userCols+" FROM users WHERE email = ?", email))
}
func (d *DB) UserByID(ctx context.Context, id string) (*User, error) {
	return scanUser(d.row(ctx, "SELECT "+userCols+" FROM users WHERE id = ?", id))
}

func (d *DB) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := d.query(ctx, "SELECT "+userCols+" FROM users ORDER BY created_at")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

func (d *DB) SetUserFlags(ctx context.Context, id string, role string, verified, twofa bool) error {
	_, err := d.exec(ctx, "UPDATE users SET role = ?, email_verified = ?, twofa_enabled = ? WHERE id = ?", role, b2i(verified), b2i(twofa), id)
	return err
}

// SetSMSConsent records an explicit opt-in (with time and IP) or an opt-out.
func (d *DB) SetSMSConsent(ctx context.Context, id string, consent bool, ip, phone string) error {
	if consent {
		_, err := d.exec(ctx, "UPDATE users SET sms_consent = 1, sms_consent_at = ?, sms_consent_ip = ?, phone = ? WHERE id = ?", d.unix(), ip, phone, id)
		return err
	}
	_, err := d.exec(ctx, "UPDATE users SET sms_consent = 0, sms_consent_at = NULL, sms_consent_ip = '', phone = ? WHERE id = ?", phone, id)
	return err
}

// Sessions and tokens store only SHA-256 hashes of the secrets.

func (d *DB) CreateSession(ctx context.Context, idHash, userID, csrf string, expires int64) error {
	_, err := d.exec(ctx, "INSERT INTO sessions (id_hash, user_id, csrf, created_at, expires_at) VALUES (?,?,?,?,?)", idHash, userID, csrf, d.unix(), expires)
	return err
}

func (d *DB) SessionUser(ctx context.Context, idHash string) (*User, string, error) {
	var uid, csrf string
	var exp int64
	err := d.row(ctx, "SELECT user_id, csrf, expires_at FROM sessions WHERE id_hash = ?", idHash).Scan(&uid, &csrf, &exp)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && exp <= d.unix()) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	u, err := d.UserByID(ctx, uid)
	return u, csrf, err
}

func (d *DB) DeleteSession(ctx context.Context, idHash string) error {
	_, err := d.exec(ctx, "DELETE FROM sessions WHERE id_hash = ?", idHash)
	return err
}

type APIToken struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	CreatedAt  int64  `json:"created_at"`
	ExpiresAt  int64  `json:"expires_at"`
	LastUsedAt *int64 `json:"last_used_at,omitempty"`
}

func (d *DB) CreateAPIToken(ctx context.Context, userID, name, hash string, expires int64) (*APIToken, error) {
	t := &APIToken{ID: NewID()[:16], Name: name, CreatedAt: d.unix(), ExpiresAt: expires}
	_, err := d.exec(ctx, "INSERT INTO api_tokens (id, user_id, name, token_hash, created_at, expires_at) VALUES (?,?,?,?,?,?)", t.ID, userID, name, hash, t.CreatedAt, expires)
	return t, err
}

func (d *DB) TokenUser(ctx context.Context, hash string) (*User, error) {
	var id, uid string
	var exp int64
	err := d.row(ctx, "SELECT id, user_id, expires_at FROM api_tokens WHERE token_hash = ? AND revoked_at IS NULL", hash).Scan(&id, &uid, &exp)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && exp <= d.unix()) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if _, err := d.exec(ctx, "UPDATE api_tokens SET last_used_at = ? WHERE id = ?", d.unix(), id); err != nil {
		return nil, err
	}
	return d.UserByID(ctx, uid)
}

func (d *DB) ListAPITokens(ctx context.Context, userID string) ([]APIToken, error) {
	rows, err := d.query(ctx, "SELECT id, name, created_at, expires_at, last_used_at FROM api_tokens WHERE user_id = ? AND kind = 'user' AND revoked_at IS NULL ORDER BY created_at", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIToken{}
	for rows.Next() {
		var t APIToken
		var lu sql.NullInt64
		if err := rows.Scan(&t.ID, &t.Name, &t.CreatedAt, &t.ExpiresAt, &lu); err != nil {
			return nil, err
		}
		t.LastUsedAt = nullInt(lu)
		out = append(out, t)
	}
	return out, rows.Err()
}

func (d *DB) DeleteAPIToken(ctx context.Context, userID, id string) error {
	r, err := d.exec(ctx, "UPDATE api_tokens SET revoked_at = ? WHERE id = ? AND user_id = ? AND revoked_at IS NULL", d.unix(), id, userID)
	return affected(r, err)
}

func affected(r sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Email codes (verification and 2FA). Codes are stored hashed, expire, and
// are invalidated after 5 wrong attempts.

func (d *DB) CreateEmailCode(ctx context.Context, userID, purpose, codeHash string, ttl int64) (string, error) {
	id := NewID()
	if _, err := d.exec(ctx, "UPDATE email_codes SET used = 1 WHERE user_id = ? AND purpose = ? AND used = 0", userID, purpose); err != nil {
		return "", err
	}
	_, err := d.exec(ctx, "INSERT INTO email_codes (id, user_id, purpose, code_hash, created_at, expires_at) VALUES (?,?,?,?,?,?)", id, userID, purpose, codeHash, d.unix(), d.unix()+ttl)
	return id, err
}

var ErrCodeInvalid = errors.New("invalid or expired code")

// CheckEmailCode verifies a code by challenge id (or latest for the user when
// id is empty) and consumes it on success.
func (d *DB) CheckEmailCode(ctx context.Context, id, userID, purpose string, match func(hash string) bool) (string, error) {
	q := "SELECT id, user_id, code_hash, attempts, used, expires_at FROM email_codes WHERE purpose = ? AND "
	arg := id
	if id != "" {
		q += "id = ?"
	} else {
		q += "user_id = ? AND used = 0 ORDER BY created_at DESC LIMIT 1"
		arg = userID
	}
	var cid, uid, hash string
	var attempts, used int
	var exp int64
	err := d.row(ctx, q, purpose, arg).Scan(&cid, &uid, &hash, &attempts, &used, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrCodeInvalid
	}
	if err != nil {
		return "", err
	}
	if used == 1 || attempts >= 5 || exp <= d.unix() {
		return "", ErrCodeInvalid
	}
	if !match(hash) {
		_, err := d.exec(ctx, "UPDATE email_codes SET attempts = attempts + 1 WHERE id = ?", cid)
		if err != nil {
			return "", err
		}
		return "", ErrCodeInvalid
	}
	r, err := d.exec(ctx, "UPDATE email_codes SET used = 1 WHERE id = ? AND used = 0", cid)
	if err := affected(r, err); err != nil {
		return "", ErrCodeInvalid
	}
	return uid, nil
}

func lowerKey(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// SetPassword replaces a user's password hash and ends all of their sessions.
func (d *DB) SetPassword(ctx context.Context, userID, hash string) error {
	if _, err := d.exec(ctx, "UPDATE users SET password_hash = ? WHERE id = ?", hash, userID); err != nil {
		return err
	}
	_, err := d.exec(ctx, "DELETE FROM sessions WHERE user_id = ?", userID)
	return err
}
