package store

import (
	"context"
	"database/sql"
	"errors"
)

type Instance struct {
	ID                 string `json:"id"`
	UserID             string `json:"-"`
	Name               string `json:"name"`
	Status             string `json:"status"`
	MemoryMB           int    `json:"memory_mb"`
	EvictionPolicy     string `json:"eviction_policy"`
	ConfigJSON         string `json:"-"`
	EncryptionProvider string `json:"encryption_provider"`
	EncryptionKeyRef   string `json:"-"`
	CreatedAt          int64  `json:"created_at"`
	UpdatedAt          int64  `json:"updated_at"`
}

const instCols = "id, user_id, name, status, memory_mb, eviction_policy, config_json, encryption_provider, encryption_key_ref, created_at, updated_at"

func scanInst(s interface{ Scan(...any) error }) (*Instance, error) {
	var i Instance
	if err := s.Scan(&i.ID, &i.UserID, &i.Name, &i.Status, &i.MemoryMB, &i.EvictionPolicy, &i.ConfigJSON, &i.EncryptionProvider, &i.EncryptionKeyRef, &i.CreatedAt, &i.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &i, nil
}

func (d *DB) CreateInstance(ctx context.Context, i *Instance) error {
	i.ID, i.CreatedAt, i.UpdatedAt = NewID(), d.unix(), d.unix()
	_, err := d.exec(ctx, "INSERT INTO instances ("+instCols+") VALUES (?,?,?,?,?,?,?,?,?,?,?)",
		i.ID, i.UserID, i.Name, i.Status, i.MemoryMB, i.EvictionPolicy, i.ConfigJSON, i.EncryptionProvider, i.EncryptionKeyRef, i.CreatedAt, i.UpdatedAt)
	if isUnique(err) {
		return ErrConflict
	}
	return err
}

// Instance returns an instance only when it belongs to userID.
func (d *DB) Instance(ctx context.Context, userID, id string) (*Instance, error) {
	return scanInst(d.row(ctx, "SELECT "+instCols+" FROM instances WHERE id = ? AND user_id = ?", id, userID))
}

func (d *DB) Instances(ctx context.Context, userID string) ([]Instance, error) {
	rows, err := d.query(ctx, "SELECT "+instCols+" FROM instances WHERE user_id = ? ORDER BY created_at", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Instance{}
	for rows.Next() {
		i, err := scanInst(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *i)
	}
	return out, rows.Err()
}

func (d *DB) UpdateInstance(ctx context.Context, i *Instance) error {
	i.UpdatedAt = d.unix()
	r, err := d.exec(ctx, "UPDATE instances SET status = ?, memory_mb = ?, eviction_policy = ?, config_json = ?, updated_at = ? WHERE id = ? AND user_id = ?",
		i.Status, i.MemoryMB, i.EvictionPolicy, i.ConfigJSON, i.UpdatedAt, i.ID, i.UserID)
	return affected(r, err)
}

func (d *DB) DeleteInstance(ctx context.Context, userID, id string) error {
	r, err := d.exec(ctx, "DELETE FROM instances WHERE id = ? AND user_id = ?", id, userID)
	return affected(r, err)
}

type ACLUser struct {
	Username  string `json:"username"`
	Rules     string `json:"rules"`
	CreatedAt int64  `json:"created_at"`
}

func (d *DB) AddACLUser(ctx context.Context, instID, username, hash, rules string) (*ACLUser, error) {
	a := &ACLUser{Username: username, Rules: rules, CreatedAt: d.unix()}
	_, err := d.exec(ctx, "INSERT INTO instance_acl_users (id, instance_id, username, password_hash, rules, created_at) VALUES (?,?,?,?,?,?)", NewID(), instID, username, hash, rules, a.CreatedAt)
	if isUnique(err) {
		return nil, ErrConflict
	}
	return a, err
}

func (d *DB) ACLUsers(ctx context.Context, instID string) ([]ACLUser, error) {
	rows, err := d.query(ctx, "SELECT username, rules, created_at FROM instance_acl_users WHERE instance_id = ? ORDER BY username", instID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ACLUser{}
	for rows.Next() {
		var a ACLUser
		if err := rows.Scan(&a.Username, &a.Rules, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (d *DB) DeleteACLUser(ctx context.Context, instID, username string) error {
	r, err := d.exec(ctx, "DELETE FROM instance_acl_users WHERE instance_id = ? AND username = ?", instID, username)
	return affected(r, err)
}

type InstanceKey struct {
	ID        string `json:"id"`
	Scope     string `json:"scope"`
	Prefix    string `json:"prefix"`
	ExpiresAt int64  `json:"expires_at"`
	CreatedAt int64  `json:"created_at"`
}

func (d *DB) AddKey(ctx context.Context, instID string, k *InstanceKey, sha string) error {
	k.CreatedAt = d.unix()
	_, err := d.exec(ctx, "INSERT INTO instance_keys (id, instance_id, scope, prefix, secret_sha256, expires_at, created_at) VALUES (?,?,?,?,?,?,?)", k.ID, instID, k.Scope, k.Prefix, sha, k.ExpiresAt, k.CreatedAt)
	return err
}

func (d *DB) Keys(ctx context.Context, instID string) ([]InstanceKey, error) {
	rows, err := d.query(ctx, "SELECT id, scope, prefix, expires_at, created_at FROM instance_keys WHERE instance_id = ? ORDER BY created_at", instID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InstanceKey{}
	for rows.Next() {
		var k InstanceKey
		if err := rows.Scan(&k.ID, &k.Scope, &k.Prefix, &k.ExpiresAt, &k.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (d *DB) DeleteKey(ctx context.Context, instID, id string) error {
	r, err := d.exec(ctx, "DELETE FROM instance_keys WHERE instance_id = ? AND id = ?", instID, id)
	return affected(r, err)
}
