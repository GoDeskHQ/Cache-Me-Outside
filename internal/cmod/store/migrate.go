package store

import (
	"context"
	"fmt"
	"strings"
)

// Migration versions are append-only. Never renumber or edit an applied one;
// add a new version instead.
type migration struct {
	version int
	name    string
	stmts   []string
}

var migrations = []migration{
	{1, "core schema", []string{
		"CREATE TABLE users (id TEXT PRIMARY KEY, email TEXT NOT NULL UNIQUE, password_hash TEXT NOT NULL, role TEXT NOT NULL DEFAULT 'user', email_verified INTEGER NOT NULL DEFAULT 0, twofa_enabled INTEGER NOT NULL DEFAULT 0, sms_consent INTEGER NOT NULL DEFAULT 0, sms_consent_at BIGINT, sms_consent_ip TEXT NOT NULL DEFAULT '', phone TEXT NOT NULL DEFAULT '', disabled INTEGER NOT NULL DEFAULT 0, created_at BIGINT NOT NULL)",
		"CREATE TABLE sessions (id_hash TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, csrf TEXT NOT NULL, created_at BIGINT NOT NULL, expires_at BIGINT NOT NULL)",
		"CREATE INDEX sessions_user ON sessions(user_id)",
		"CREATE TABLE api_tokens (id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, name TEXT NOT NULL, token_hash TEXT NOT NULL UNIQUE, created_at BIGINT NOT NULL, expires_at BIGINT NOT NULL, last_used_at BIGINT)",
		"CREATE INDEX api_tokens_user ON api_tokens(user_id)",
		"CREATE TABLE email_codes (id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, purpose TEXT NOT NULL, code_hash TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, used INTEGER NOT NULL DEFAULT 0, created_at BIGINT NOT NULL, expires_at BIGINT NOT NULL)",
		"CREATE INDEX email_codes_user ON email_codes(user_id, purpose)",
	}},
	{2, "billing", []string{
		"CREATE TABLE coupons (code_key TEXT PRIMARY KEY, code TEXT NOT NULL, percent_off INTEGER NOT NULL, enabled INTEGER NOT NULL DEFAULT 1, max_uses INTEGER, uses INTEGER NOT NULL DEFAULT 0, builtin INTEGER NOT NULL DEFAULT 0, created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL)",
		"CREATE TABLE subscriptions (id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, plan TEXT NOT NULL, status TEXT NOT NULL, gateway TEXT NOT NULL, coupon_code TEXT NOT NULL DEFAULT '', percent_off INTEGER NOT NULL DEFAULT 0, external_ref TEXT NOT NULL DEFAULT '', created_at BIGINT NOT NULL, activated_at BIGINT)",
		"CREATE INDEX subscriptions_user ON subscriptions(user_id)",
		"CREATE TABLE webhook_events (id TEXT PRIMARY KEY, gateway TEXT NOT NULL, received_at BIGINT NOT NULL)",
	}},
	{3, "analytics and crm", []string{
		"CREATE TABLE analytics_events (id TEXT PRIMARY KEY, kind TEXT NOT NULL, path TEXT NOT NULL, day TEXT NOT NULL, vw INTEGER NOT NULL, vh INTEGER NOT NULL, x_milli INTEGER, y_milli INTEGER, created_at BIGINT NOT NULL)",
		"CREATE INDEX analytics_path_day ON analytics_events(path, day)",
		"CREATE TABLE leads (id TEXT PRIMARY KEY, name TEXT NOT NULL, email TEXT NOT NULL, company TEXT NOT NULL DEFAULT '', message TEXT NOT NULL, source TEXT NOT NULL DEFAULT 'contact-form', status TEXT NOT NULL DEFAULT 'new', sms_consent INTEGER NOT NULL DEFAULT 0, created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL, deleted_at BIGINT)",
		"CREATE INDEX leads_status ON leads(status)",
		"CREATE TABLE lead_notes (id TEXT PRIMARY KEY, lead_id TEXT NOT NULL REFERENCES leads(id) ON DELETE CASCADE, author_id TEXT NOT NULL, body TEXT NOT NULL, created_at BIGINT NOT NULL)",
	}},
	{4, "instances and nodes", []string{
		"CREATE TABLE nodes (name TEXT PRIMARY KEY, version TEXT NOT NULL DEFAULT '', healthy INTEGER NOT NULL DEFAULT 0, last_seen BIGINT NOT NULL)",
		"CREATE TABLE instances (id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, name TEXT NOT NULL, status TEXT NOT NULL, memory_mb INTEGER NOT NULL, eviction_policy TEXT NOT NULL, config_json TEXT NOT NULL DEFAULT '{}', encryption_provider TEXT NOT NULL DEFAULT 'none', encryption_key_ref TEXT NOT NULL DEFAULT '', created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL, UNIQUE(user_id, name))",
		"CREATE TABLE instance_acl_users (id TEXT PRIMARY KEY, instance_id TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE, username TEXT NOT NULL, password_hash TEXT NOT NULL, rules TEXT NOT NULL, created_at BIGINT NOT NULL, UNIQUE(instance_id, username))",
		"CREATE TABLE instance_keys (id TEXT PRIMARY KEY, instance_id TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE, scope TEXT NOT NULL, prefix TEXT NOT NULL DEFAULT '', secret_sha256 TEXT NOT NULL, expires_at BIGINT NOT NULL DEFAULT 0, created_at BIGINT NOT NULL)",
	}},
	{5, "observed instance state", []string{
		"CREATE TABLE instance_observed (instance_id TEXT PRIMARY KEY REFERENCES instances(id) ON DELETE CASCADE, node TEXT NOT NULL, status TEXT NOT NULL, used_memory_bytes BIGINT NOT NULL DEFAULT 0, max_memory_bytes BIGINT NOT NULL DEFAULT 0, keys_count BIGINT NOT NULL DEFAULT 0, ops_per_sec DOUBLE PRECISION NOT NULL DEFAULT 0, hit_ratio DOUBLE PRECISION NOT NULL DEFAULT 0, connected_clients BIGINT NOT NULL DEFAULT 0, updated_at BIGINT NOT NULL)",
	}},
	{6, "audit log", []string{
		"CREATE TABLE audit_log (id TEXT PRIMARY KEY, at BIGINT NOT NULL, actor_id TEXT NOT NULL DEFAULT '', actor_email TEXT NOT NULL DEFAULT '', action TEXT NOT NULL, target TEXT NOT NULL DEFAULT '', result TEXT NOT NULL, ip TEXT NOT NULL DEFAULT '', detail TEXT NOT NULL DEFAULT '')",
		"CREATE INDEX audit_log_at ON audit_log (at)",
		"CREATE INDEX audit_log_action ON audit_log (action, at)",
	}},
	{7, "instance snapshots", []string{
		"CREATE TABLE instance_snapshots (id TEXT PRIMARY KEY, instance_id TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE, status TEXT NOT NULL, requested_by TEXT NOT NULL DEFAULT '', node TEXT NOT NULL DEFAULT '', detail TEXT NOT NULL DEFAULT '', requested_at BIGINT NOT NULL, updated_at BIGINT NOT NULL)",
		"CREATE INDEX instance_snapshots_instance ON instance_snapshots (instance_id, requested_at)",
		"CREATE INDEX instance_snapshots_status ON instance_snapshots (status)",
	}},
	{8, "agent memory service", []string{
		"CREATE TABLE memory_banks (id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, name TEXT NOT NULL, retention_days INTEGER NOT NULL DEFAULT 0, created_at BIGINT NOT NULL, UNIQUE (user_id, name))",
		"CREATE TABLE memories (id TEXT PRIMARY KEY, bank_id TEXT NOT NULL REFERENCES memory_banks(id) ON DELETE CASCADE, kind TEXT NOT NULL, key TEXT NOT NULL DEFAULT '', content TEXT NOT NULL, tags TEXT NOT NULL DEFAULT '', session TEXT NOT NULL DEFAULT '', hash TEXT NOT NULL, created_at BIGINT NOT NULL, expires_at BIGINT NOT NULL DEFAULT 0, superseded_by TEXT NOT NULL DEFAULT '', superseded_at BIGINT NOT NULL DEFAULT 0)",
		"CREATE INDEX memories_bank_live ON memories (bank_id, superseded_by, created_at)",
		"CREATE INDEX memories_bank_key ON memories (bank_id, key)",
		"CREATE TABLE memory_artifacts (bank_id TEXT NOT NULL REFERENCES memory_banks(id) ON DELETE CASCADE, hash TEXT NOT NULL, name TEXT NOT NULL, mime TEXT NOT NULL, size BIGINT NOT NULL, data TEXT NOT NULL, created_at BIGINT NOT NULL, PRIMARY KEY (bank_id, hash))",
		"CREATE TABLE memory_checkpoints (id TEXT PRIMARY KEY, bank_id TEXT NOT NULL REFERENCES memory_banks(id) ON DELETE CASCADE, name TEXT NOT NULL, count INTEGER NOT NULL, created_at BIGINT NOT NULL)",
		"CREATE TABLE memory_locks (bank_id TEXT NOT NULL REFERENCES memory_banks(id) ON DELETE CASCADE, name TEXT NOT NULL, owner TEXT NOT NULL, token TEXT NOT NULL, expires_at BIGINT NOT NULL, PRIMARY KEY (bank_id, name))",
	}},
	{9, "node platform and migration settling", []string{
		"ALTER TABLE nodes ADD COLUMN platform TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE nodes ADD COLUMN settling_until BIGINT NOT NULL DEFAULT 0",
		"ALTER TABLE nodes ADD COLUMN last_stun_ms BIGINT NOT NULL DEFAULT 0",
	}},
	{10, "hypervisor integrations", []string{
		"CREATE TABLE hypervisors (id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, kind TEXT NOT NULL, name TEXT NOT NULL, base_url TEXT NOT NULL, auth_user TEXT NOT NULL DEFAULT '', secret_sealed TEXT NOT NULL, verify_tls INTEGER NOT NULL DEFAULT 1, match_tag TEXT NOT NULL DEFAULT 'cmo', last_status TEXT NOT NULL DEFAULT '', last_error TEXT NOT NULL DEFAULT '', last_checked BIGINT NOT NULL DEFAULT 0, created_at BIGINT NOT NULL)",
		"CREATE INDEX hypervisors_user ON hypervisors (user_id, created_at)",
	}},
	{11, "persistence disk safety telemetry", []string{
		"ALTER TABLE instance_observed ADD COLUMN disk_free_bytes BIGINT NOT NULL DEFAULT 0",
		"ALTER TABLE instance_observed ADD COLUMN disk_total_bytes BIGINT NOT NULL DEFAULT 0",
		"ALTER TABLE instance_observed ADD COLUMN persist_bytes BIGINT NOT NULL DEFAULT 0",
		"ALTER TABLE instance_observed ADD COLUMN persist_max_bytes BIGINT NOT NULL DEFAULT 0",
		"ALTER TABLE instance_observed ADD COLUMN disk_guard_active INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE instance_observed ADD COLUMN disk_guard_reason TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE instance_observed ADD COLUMN disk_guard_trips BIGINT NOT NULL DEFAULT 0",
		"ALTER TABLE instance_observed ADD COLUMN disk_pruned_files BIGINT NOT NULL DEFAULT 0",
		"ALTER TABLE nodes ADD COLUMN disk TEXT NOT NULL DEFAULT ''",
	}},
	{12, "scoped api tokens, admin tokens, oauth authorize", []string{
		"ALTER TABLE api_tokens ADD COLUMN scopes TEXT NOT NULL DEFAULT '*'",
		"ALTER TABLE api_tokens ADD COLUMN prefix TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE api_tokens ADD COLUMN kind TEXT NOT NULL DEFAULT 'user'",
		"ALTER TABLE api_tokens ADD COLUMN created_by TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE api_tokens ADD COLUMN revoked_at BIGINT",
		"CREATE INDEX api_tokens_kind ON api_tokens (kind)",
		"CREATE TABLE oauth_clients (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, name TEXT NOT NULL, redirect_uris TEXT NOT NULL, created_at BIGINT NOT NULL)",
		"CREATE TABLE oauth_codes (code_hash TEXT PRIMARY KEY, client_id TEXT NOT NULL REFERENCES oauth_clients(id) ON DELETE CASCADE, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, redirect_uri TEXT NOT NULL, scopes TEXT NOT NULL, code_challenge TEXT NOT NULL, expires_at BIGINT NOT NULL, used INTEGER NOT NULL DEFAULT 0)",
		"CREATE TABLE oauth_grants (id TEXT PRIMARY KEY, client_id TEXT NOT NULL REFERENCES oauth_clients(id) ON DELETE CASCADE, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, scopes TEXT NOT NULL, access_hash TEXT NOT NULL UNIQUE, refresh_hash TEXT NOT NULL UNIQUE, access_expires_at BIGINT NOT NULL, created_at BIGINT NOT NULL, last_used_at BIGINT, revoked_at BIGINT)",
		"CREATE INDEX oauth_grants_user ON oauth_grants (user_id, created_at)",
		"CREATE TABLE idempotency_keys (actor TEXT NOT NULL, idem_key TEXT NOT NULL, method TEXT NOT NULL, path TEXT NOT NULL, req_hash TEXT NOT NULL, status INTEGER NOT NULL, body TEXT NOT NULL, created_at BIGINT NOT NULL, PRIMARY KEY (actor, idem_key))",
	}},
}

// Migrate applies every pending migration, each in its own transaction.
// Running it again is a no-op.
func (d *DB) Migrate(ctx context.Context) (applied []int, err error) {
	if _, err := d.exec(ctx, "CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at BIGINT NOT NULL)"); err != nil {
		return nil, err
	}
	have := map[int]bool{}
	rows, err := d.query(ctx, "SELECT version FROM schema_migrations")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			rows.Close()
			return nil, err
		}
		have[v] = true
	}
	rows.Close()
	for i, m := range migrations {
		if m.version != i+1 {
			return applied, fmt.Errorf("migration list is not contiguous at %d", m.version)
		}
		if have[m.version] {
			continue
		}
		err := d.Tx(ctx, func(tx *Tx) error {
			for _, s := range m.stmts {
				if d.Dialect == SQLite {
					s = strings.ReplaceAll(s, "BIGINT", "INTEGER")
				}
				if _, err := tx.exec(ctx, s); err != nil {
					return fmt.Errorf("migration %d (%s): %w", m.version, m.name, err)
				}
			}
			_, err := tx.exec(ctx, "INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)", m.version, m.name, d.unix())
			return err
		})
		if err != nil {
			return applied, err
		}
		applied = append(applied, m.version)
	}
	return applied, d.seed(ctx)
}

// SchemaVersion returns the highest applied migration.
func (d *DB) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	err := d.row(ctx, "SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Scan(&v)
	return v, err
}

// GodModeCode is the built-in 100%-off coupon.
const GodModeCode = "GodMode"

func (d *DB) seed(ctx context.Context) error {
	now := d.unix()
	_, err := d.exec(ctx, "INSERT INTO coupons (code_key, code, percent_off, enabled, max_uses, uses, builtin, created_at, updated_at) VALUES (?, ?, 100, 1, 10, 0, 1, ?, ?) ON CONFLICT (code_key) DO NOTHING",
		strings.ToLower(GodModeCode), GodModeCode, now, now)
	return err
}
