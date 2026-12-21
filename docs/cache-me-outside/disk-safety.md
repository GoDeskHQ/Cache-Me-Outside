# Persistence Disk Safety

Cache Me Outside includes built-in persistence disk protection so snapshot spikes,
append-only log bursts, or orphaned temporary files can never exhaust host disk
space and crash a node.

## 1. Engine Configuration

All settings are modifiable at runtime via `CONFIG SET` or the headless CLI
(`cmo disk config`).

| Setting | Default | Description |
|---|---|---|
| `cmo-disk-min-free` | `0` (off) | Minimum free bytes required on the persistence filesystem before starting RDB saves, forkless snapshots, AOF rewrites, or AOF appends. |
| `cmo-disk-max-pct` | `0` (off) | Maximum filesystem used percentage allowed (`1`–`99`). When usage meets or exceeds this threshold, the guard trips. |
| `cmo-disk-guard-action` | `skip-save` | Action when the guard trips: `skip-save` skips/pauses persistence writes while keeping existing valid files intact; `stop-writes` also refuses client write commands with `MISCONF` until headroom recovers. |
| `cmo-persist-max-bytes` | `0` (unlimited) | Hard cap on total bytes in the persistence directory (RDB + AOF + temp + warm checkpoint). |
| `cmo-rdb-max-bytes` | `0` (unlimited) | Hard cap on RDB snapshot size, checked both before saving and on the temporary file before atomic rename. |
| `cmo-aof-max-bytes` | `0` (unlimited) | Hard cap on total AOF size (base + incremental + pending append). |
| `cmo-disk-auto-prune` | `yes` | Automatically prunes orphaned `temp-*.rdb`, `temp-rewriteaof-*.aof`, and `temp-forkless-*.rdb` files at startup, on a 60-second cron tick, and before refusing a save under pressure. Never removes active persistence files or temp files owned by a running child job. |

## 2. Telemetry (`INFO persistence`)

The engine exposes real-time disk safety metrics in `INFO persistence`:

- `cmo_disk_guard_active`, `cmo_disk_guard_action`, `cmo_disk_guard_reason`
- `cmo_disk_guard_trips`, `cmo_disk_rdb_blocked`, `cmo_disk_aof_blocked`
- `cmo_disk_fs_total_bytes`, `cmo_disk_fs_free_bytes`, `cmo_disk_fs_used_pct`
- `cmo_disk_persist_bytes`, `cmo_disk_rdb_bytes`, `cmo_disk_aof_bytes`, `cmo_disk_temp_bytes`
- `cmo_disk_min_free_bytes`, `cmo_disk_max_pct`, `cmo_disk_persist_max_bytes`, `cmo_disk_rdb_max_bytes`, `cmo_disk_aof_max_bytes`
- `cmo_disk_pruned_files`, `cmo_disk_pruned_bytes`

## 3. Headless CLI (`cmo disk` / `cmo persistence`)

Manage disk safety headlessly from the command line:

```bash
# Inspect live persistence headroom, caps, and guard state
cmo disk status --addr 127.0.0.1:6379 --json

# Configure headroom and strict caps at runtime
cmo disk config --addr 127.0.0.1:6379 \
  --min-free 2gb --max-pct 85 --action skip-save \
  --persist-max 10gb --rdb-max 4gb --aof-max 6gb

# Prune orphaned temp/partial files from a local persistence or backup directory
cmo disk prune --dir /var/lib/cache-me-outside --dry-run
cmo disk prune --dir /var/lib/cache-me-outside
```

## 4. Backup Retention (`deploy/backup.sh`)

`deploy/backup.sh` enforces count, age, total size, and free-space retention
while **never deleting the newest valid backup**:

- `CMO_BACKUP_KEEP` (default `7`): minimum newest backups retained by age pruning.
- `CMO_BACKUP_MAX_AGE_DAYS` (default `30`): age threshold for backups beyond `KEEP`.
- `CMO_BACKUP_MAX_BYTES` (default `0`): hard total size cap across all `cmo-*.rdb` backups.
- `CMO_BACKUP_MIN_FREE` (default `0`): minimum free bytes required on `CMO_BACKUP_DIR`; pre-flight pruning runs first and refuses the backup if headroom remains short.

## 5. Dashboard, Prometheus & Grafana

- **Node agent (`cmo-agent`)** collects both engine `INFO persistence` disk metrics and host filesystem headroom on every reconcile/heartbeat cycle.
- **Monitoring dashboard** displays per-instance persistence usage, disk headroom, guard status, and host disk space, raising critical alerts when the guard trips and warning alerts above 80% of cap or below 15% free space.
- **Authenticated Prometheus endpoint** (`GET /api/admin/metrics`, admin or bearer node token only — never exposed publicly) emits:
  - `cmo_persistence_disk_free_bytes`
  - `cmo_persistence_disk_total_bytes`
  - `cmo_persistence_disk_used_pct`
  - `cmo_persistence_dir_bytes`
  - `cmo_persistence_cap_bytes`
  - `cmo_persistence_guard_active`
  - `cmo_persistence_guard_blocked_total`
  - `cmo_persistence_pruned_files_total`
- **Grafana export** (`GET /api/monitoring/grafana-dashboard`) includes persistence disk headroom and storage panels out of the box.

## 6. Deterministic Disk-Full Drill

`tests/unit/cmo-disk-safety.tcl` runs in CI without requiring root mounts or
Docker-in-Docker by using `cmo-disk-test-free-bytes` to simulate disk
exhaustion, verifying:

1. `SAVE` and `BGSAVE` are refused cleanly without corrupting the existing RDB.
2. `cmo-disk-guard-action stop-writes` rejects writes with `MISCONF` and automatically recovers when headroom returns.
3. `cmo-rdb-max-bytes` and `cmo-aof-max-bytes` enforce hard caps during snapshot and AOF write bursts.
4. Orphaned `temp-*.rdb` files are automatically pruned without touching the live `dump.rdb`.
