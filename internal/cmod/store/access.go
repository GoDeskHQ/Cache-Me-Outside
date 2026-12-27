package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Scoped API tokens (user-account tokens and admin dashboard tokens) and the
// OAuth 2.0 authorization-code + PKCE grants behind the Authorize page.
// Only SHA-256 hashes of secrets are stored.

type ScopedToken struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Kind       string   `json:"kind"` // user | admin_global | admin_fine
	Prefix     string   `json:"prefix"`
	Scopes     []string `json:"scopes"`
	CreatedBy  string   `json:"created_by,omitempty"`
	CreatedAt  int64    `json:"created_at"`
	ExpiresAt  int64    `json:"expires_at"`
	LastUsedAt *int64   `json:"last_used_at,omitempty"`
	RevokedAt  *int64   `json:"revoked_at,omitempty"`
	OwnerID    string   `json:"owner_id,omitempty"`
}

func SplitScopes(s string) []string {
	out := []string{}
	for _, p := range strings.Split(s, " ") {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// SetTokenMeta records scope, kind, display prefix and creator for a token
// created through CreateAPIToken.
func (d *DB) SetTokenMeta(ctx context.Context, id, kind, prefix string, scopes []string, createdBy string) error {
	_, err := d.exec(ctx, "UPDATE api_tokens SET kind = ?, prefix = ?, scopes = ?, created_by = ? WHERE id = ?", kind, prefix, strings.Join(scopes, " "), createdBy, id)
	return err
}

// TokenRecord resolves a bearer hash to its token metadata and owner. Revoked
// and expired tokens resolve to ErrNotFound so callers answer 401.
func (d *DB) TokenRecord(ctx context.Context, hash string) (*ScopedToken, *User, error) {
	var t ScopedToken
	var uid, scopes string
	var lu, rv sql.NullInt64
	err := d.row(ctx, "SELECT id, user_id, name, kind, prefix, scopes, created_by, created_at, expires_at, last_used_at, revoked_at FROM api_tokens WHERE token_hash = ?", hash).
		Scan(&t.ID, &uid, &t.Name, &t.Kind, &t.Prefix, &scopes, &t.CreatedBy, &t.CreatedAt, &t.ExpiresAt, &lu, &rv)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (t.ExpiresAt <= d.unix() || rv.Valid)) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	t.Scopes = SplitScopes(scopes)
	t.LastUsedAt = nullInt(lu)
	if _, err := d.exec(ctx, "UPDATE api_tokens SET last_used_at = ? WHERE id = ?", d.unix(), t.ID); err != nil {
		return nil, nil, err
	}
	u, err := d.UserByID(ctx, uid)
	return &t, u, err
}

func scanScoped(rows *sql.Rows) (ScopedToken, error) {
	var t ScopedToken
	var scopes string
	var lu, rv sql.NullInt64
	err := rows.Scan(&t.ID, &t.OwnerID, &t.Name, &t.Kind, &t.Prefix, &scopes, &t.CreatedBy, &t.CreatedAt, &t.ExpiresAt, &lu, &rv)
	t.Scopes = SplitScopes(scopes)
	t.LastUsedAt = nullInt(lu)
	t.RevokedAt = nullInt(rv)
	return t, err
}

const scopedCols = "id, user_id, name, kind, prefix, scopes, created_by, created_at, expires_at, last_used_at, revoked_at"

// ListScopedTokens lists a user's own (kind "user") tokens, newest first.
func (d *DB) ListScopedTokens(ctx context.Context, userID string) ([]ScopedToken, error) {
	return d.listScoped(ctx, "SELECT "+scopedCols+" FROM api_tokens WHERE user_id = ? AND kind = 'user' ORDER BY created_at DESC, id", userID)
}

// ListAdminTokens lists every admin dashboard token (global and fine-grained).
func (d *DB) ListAdminTokens(ctx context.Context) ([]ScopedToken, error) {
	return d.listScoped(ctx, "SELECT "+scopedCols+" FROM api_tokens WHERE kind IN ('admin_global','admin_fine') ORDER BY created_at DESC, id")
}

func (d *DB) listScoped(ctx context.Context, q string, args ...any) ([]ScopedToken, error) {
	rows, err := d.query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ScopedToken{}
	for rows.Next() {
		t, err := scanScoped(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeUserToken revokes one of the caller's own tokens immediately.
func (d *DB) RevokeUserToken(ctx context.Context, userID, id string) error {
	r, err := d.exec(ctx, "UPDATE api_tokens SET revoked_at = ? WHERE id = ? AND user_id = ? AND kind = 'user' AND revoked_at IS NULL", d.unix(), id, userID)
	return affected(r, err)
}

// RevokeAdminToken revokes an admin dashboard token immediately.
func (d *DB) RevokeAdminToken(ctx context.Context, id string) error {
	r, err := d.exec(ctx, "UPDATE api_tokens SET revoked_at = ? WHERE id = ? AND kind IN ('admin_global','admin_fine') AND revoked_at IS NULL", d.unix(), id)
	return affected(r, err)
}

// ---- OAuth clients, codes and grants ----

type OAuthClient struct {
	ID           string   `json:"id"`
	OwnerID      string   `json:"owner_id,omitempty"`
	Name         string   `json:"name"`
	RedirectURIs []string `json:"redirect_uris"`
	CreatedAt    int64    `json:"created_at"`
}

func (d *DB) CreateOAuthClient(ctx context.Context, ownerID, name string, uris []string) (*OAuthClient, error) {
	c := &OAuthClient{ID: "cmo_app_" + NewID()[:16], OwnerID: ownerID, Name: name, RedirectURIs: uris, CreatedAt: d.unix()}
	_, err := d.exec(ctx, "INSERT INTO oauth_clients (id, owner_id, name, redirect_uris, created_at) VALUES (?,?,?,?,?)", c.ID, ownerID, name, strings.Join(uris, "\n"), c.CreatedAt)
	return c, err
}

func (d *DB) OAuthClient(ctx context.Context, id string) (*OAuthClient, error) {
	var c OAuthClient
	var uris string
	err := d.row(ctx, "SELECT id, owner_id, name, redirect_uris, created_at FROM oauth_clients WHERE id = ?", id).Scan(&c.ID, &c.OwnerID, &c.Name, &uris, &c.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	c.RedirectURIs = []string{}
	for _, u := range strings.Split(uris, "\n") {
		if u != "" {
			c.RedirectURIs = append(c.RedirectURIs, u)
		}
	}
	return &c, err
}

func (d *DB) ListOAuthClients(ctx context.Context, ownerID string) ([]OAuthClient, error) {
	rows, err := d.query(ctx, "SELECT id FROM oauth_clients WHERE owner_id = ? ORDER BY created_at DESC", ownerID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	out := []OAuthClient{}
	for _, id := range ids {
		c, err := d.OAuthClient(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, nil
}

// DeleteOAuthClient removes an app owned by ownerID and, by cascade, its grants.
func (d *DB) DeleteOAuthClient(ctx context.Context, ownerID, id string) error {
	r, err := d.exec(ctx, "DELETE FROM oauth_clients WHERE id = ? AND owner_id = ?", id, ownerID)
	return affected(r, err)
}

func (d *DB) SaveOAuthCode(ctx context.Context, codeHash, clientID, userID, redirect, scopes, challenge string, ttl int64) error {
	_, _ = d.exec(ctx, "DELETE FROM oauth_codes WHERE expires_at <= ?", d.unix())
	_, err := d.exec(ctx, "INSERT INTO oauth_codes (code_hash, client_id, user_id, redirect_uri, scopes, code_challenge, expires_at) VALUES (?,?,?,?,?,?,?)", codeHash, clientID, userID, redirect, scopes, challenge, d.unix()+ttl)
	return err
}

type OAuthCode struct {
	ClientID, UserID, RedirectURI, Scopes, Challenge string
}

// ConsumeOAuthCode marks a code used and returns it once.
func (d *DB) ConsumeOAuthCode(ctx context.Context, codeHash string) (*OAuthCode, error) {
	r, err := d.exec(ctx, "UPDATE oauth_codes SET used = 1 WHERE code_hash = ? AND used = 0 AND expires_at > ?", codeHash, d.unix())
	if err != nil {
		return nil, err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	var c OAuthCode
	err = d.row(ctx, "SELECT client_id, user_id, redirect_uri, scopes, code_challenge FROM oauth_codes WHERE code_hash = ?", codeHash).
		Scan(&c.ClientID, &c.UserID, &c.RedirectURI, &c.Scopes, &c.Challenge)
	return &c, err
}

type OAuthGrant struct {
	ID         string   `json:"id"`
	ClientID   string   `json:"client_id"`
	ClientName string   `json:"client_name"`
	Scopes     []string `json:"scopes"`
	CreatedAt  int64    `json:"created_at"`
	LastUsedAt *int64   `json:"last_used_at,omitempty"`
}

func (d *DB) CreateGrant(ctx context.Context, clientID, userID, scopes, accessHash, refreshHash string, accessTTL int64) (string, error) {
	id := NewID()[:16]
	_, err := d.exec(ctx, "INSERT INTO oauth_grants (id, client_id, user_id, scopes, access_hash, refresh_hash, access_expires_at, created_at) VALUES (?,?,?,?,?,?,?,?)",
		id, clientID, userID, scopes, accessHash, refreshHash, d.unix()+accessTTL, d.unix())
	return id, err
}

// GrantByRefresh rotates a refresh token: returns grant id, user, client, scopes.
func (d *DB) GrantByRefresh(ctx context.Context, refreshHash string) (id, userID, clientID, scopes string, err error) {
	err = d.row(ctx, "SELECT id, user_id, client_id, scopes FROM oauth_grants WHERE refresh_hash = ? AND revoked_at IS NULL", refreshHash).Scan(&id, &userID, &clientID, &scopes)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

func (d *DB) RotateGrant(ctx context.Context, id, accessHash, refreshHash string, accessTTL int64) error {
	_, err := d.exec(ctx, "UPDATE oauth_grants SET access_hash = ?, refresh_hash = ?, access_expires_at = ? WHERE id = ? AND revoked_at IS NULL", accessHash, refreshHash, d.unix()+accessTTL, id)
	return err
}

// GrantUser resolves an OAuth access token hash.
func (d *DB) GrantUser(ctx context.Context, accessHash string) (grantID, scopes string, u *User, err error) {
	var uid string
	var exp int64
	err = d.row(ctx, "SELECT id, user_id, scopes, access_expires_at FROM oauth_grants WHERE access_hash = ? AND revoked_at IS NULL", accessHash).Scan(&grantID, &uid, &scopes, &exp)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && exp <= d.unix()) {
		return "", "", nil, ErrNotFound
	}
	if err != nil {
		return "", "", nil, err
	}
	_, _ = d.exec(ctx, "UPDATE oauth_grants SET last_used_at = ? WHERE id = ?", d.unix(), grantID)
	u, err = d.UserByID(ctx, uid)
	return grantID, scopes, u, err
}

func (d *DB) ListGrants(ctx context.Context, userID string) ([]OAuthGrant, error) {
	rows, err := d.query(ctx, "SELECT g.id, g.client_id, c.name, g.scopes, g.created_at, g.last_used_at FROM oauth_grants g JOIN oauth_clients c ON c.id = g.client_id WHERE g.user_id = ? AND g.revoked_at IS NULL ORDER BY g.created_at DESC", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OAuthGrant{}
	for rows.Next() {
		var g OAuthGrant
		var scopes string
		var lu sql.NullInt64
		if err := rows.Scan(&g.ID, &g.ClientID, &g.ClientName, &scopes, &g.CreatedAt, &lu); err != nil {
			return nil, err
		}
		g.Scopes = SplitScopes(scopes)
		g.LastUsedAt = nullInt(lu)
		out = append(out, g)
	}
	return out, rows.Err()
}

func (d *DB) RevokeGrant(ctx context.Context, userID, id string) error {
	r, err := d.exec(ctx, "UPDATE oauth_grants SET revoked_at = ? WHERE id = ? AND user_id = ? AND revoked_at IS NULL", d.unix(), id, userID)
	return affected(r, err)
}

// ---- Idempotency ----

type IdemRecord struct {
	Method, Path, ReqHash, Body string
	Status                      int
}

func (d *DB) IdemGet(ctx context.Context, actor, key string) (*IdemRecord, error) {
	var r IdemRecord
	err := d.row(ctx, "SELECT method, path, req_hash, status, body FROM idempotency_keys WHERE actor = ? AND idem_key = ? AND created_at > ?", actor, key, d.unix()-86400).
		Scan(&r.Method, &r.Path, &r.ReqHash, &r.Status, &r.Body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &r, err
}

func (d *DB) IdemPut(ctx context.Context, actor, key string, r IdemRecord) error {
	_, err := d.exec(ctx, "INSERT INTO idempotency_keys (actor, idem_key, method, path, req_hash, status, body, created_at) VALUES (?,?,?,?,?,?,?,?) ON CONFLICT (actor, idem_key) DO UPDATE SET method = excluded.method, path = excluded.path, req_hash = excluded.req_hash, status = excluded.status, body = excluded.body, created_at = excluded.created_at",
		actor, key, r.Method, r.Path, r.ReqHash, r.Status, r.Body, d.unix())
	return err
}
