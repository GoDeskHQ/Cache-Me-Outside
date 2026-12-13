package store

import (
	"context"
	"database/sql"
	"errors"
)

// DesiredInstance is what a node agent needs to reconcile one instance.
// It carries the encryption key reference (never key material).
type DesiredInstance struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Status             string `json:"status"`
	MemoryMB           int    `json:"memory_mb"`
	EvictionPolicy     string `json:"eviction_policy"`
	ConfigJSON         string `json:"config_json"`
	EncryptionProvider string `json:"encryption_provider"`
	EncryptionKeyRef   string `json:"encryption_key_ref"`
	UpdatedAt          int64  `json:"updated_at"`
}

func (d *DB) DesiredInstances(ctx context.Context) ([]DesiredInstance, error) {
	rows, err := d.query(ctx, "SELECT id, name, status, memory_mb, eviction_policy, config_json, encryption_provider, encryption_key_ref, updated_at FROM instances ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DesiredInstance{}
	for rows.Next() {
		var i DesiredInstance
		if err := rows.Scan(&i.ID, &i.Name, &i.Status, &i.MemoryMB, &i.EvictionPolicy, &i.ConfigJSON, &i.EncryptionProvider, &i.EncryptionKeyRef, &i.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// Observed is the live state a node agent reports for one instance.
type Observed struct {
	InstanceID       string  `json:"instance_id"`
	Node             string  `json:"node"`
	Status           string  `json:"status"`
	UsedMemoryBytes  int64   `json:"used_memory_bytes"`
	MaxMemoryBytes   int64   `json:"max_memory_bytes"`
	Keys             int64   `json:"keys"`
	OpsPerSec        float64 `json:"ops_per_sec"`
	HitRatio         float64 `json:"hit_ratio"`
	ConnectedClients int64   `json:"connected_clients"`
	UpdatedAt        int64   `json:"updated_at"`
}

// ReportObserved upserts reports for instances that exist; unknown ids are skipped.
func (d *DB) ReportObserved(ctx context.Context, node string, obs []Observed) (int, error) {
	n := 0
	err := d.Tx(ctx, func(x *Tx) error {
		for _, o := range obs {
			var one int
			if err := x.row(ctx, "SELECT 1 FROM instances WHERE id = ?", o.InstanceID).Scan(&one); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				return err
			}
			if _, err := x.exec(ctx, "INSERT INTO instance_observed (instance_id, node, status, used_memory_bytes, max_memory_bytes, keys_count, ops_per_sec, hit_ratio, connected_clients, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?) "+
				"ON CONFLICT (instance_id) DO UPDATE SET node = excluded.node, status = excluded.status, used_memory_bytes = excluded.used_memory_bytes, max_memory_bytes = excluded.max_memory_bytes, keys_count = excluded.keys_count, ops_per_sec = excluded.ops_per_sec, hit_ratio = excluded.hit_ratio, connected_clients = excluded.connected_clients, updated_at = excluded.updated_at",
				o.InstanceID, node, o.Status, o.UsedMemoryBytes, o.MaxMemoryBytes, o.Keys, o.OpsPerSec, o.HitRatio, o.ConnectedClients, d.unix()); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

func (d *DB) ObservedFor(ctx context.Context, instanceID string) (*Observed, error) {
	var o Observed
	err := d.row(ctx, "SELECT instance_id, node, status, used_memory_bytes, max_memory_bytes, keys_count, ops_per_sec, hit_ratio, connected_clients, updated_at FROM instance_observed WHERE instance_id = ?", instanceID).
		Scan(&o.InstanceID, &o.Node, &o.Status, &o.UsedMemoryBytes, &o.MaxMemoryBytes, &o.Keys, &o.OpsPerSec, &o.HitRatio, &o.ConnectedClients, &o.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &o, err
}
