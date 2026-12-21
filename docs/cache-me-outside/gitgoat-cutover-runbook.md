# GitGoat Cutover Runbook: Stock Cache to Cache Me Outside

This runbook covers replacing GitGoat's stock cache/session/queue container with a hardened **Cache Me Outside** instance on the same host with zero data loss and a fast rollback path.

> **Approval gate:** This document and `deploy/gitgoat/docker-compose.cmo-dropin.yml` are preparation artifacts only. **Do not execute a live GitGoat cutover or production deploy without explicit owner approval.**

## 1. Current GitGoat Usage Profile

GitGoat uses its RESP-compatible store for three workloads:
- **DB 0 (`cache`):** application object cache (strings, hashes, TTLs).
- **DB 1 (`session`):** user web sessions (strings/hashes with expiry).
- **Queue (`queue`):** background job queues (lists, sets, sorted sets, and streams).

`cmo migrate` copies strings, hashes, lists, sets, sorted sets, and **streams** (`XRANGE` / `XADD` preserving exact entry IDs and remaining `PTTL`).

## 2. Preflight & Compatibility Check

1. **Pin the image digest** in `deploy/gitgoat/.env` (copy from `deploy/gitgoat/.env.example`):
```bash
cp deploy/gitgoat/.env.example deploy/gitgoat/.env
chmod 600 deploy/gitgoat/.env
```
2. **Generate fresh credentials** (never reuse the legacy password):
```bash
openssl rand -base64 32 | tr -d '=\n'   # CMO_ADMIN_PASSWORD
openssl rand -base64 32 | tr -d '=\n'   # CMO_APP_PASSWORD
```
   Prefer mounting read-only secret files (`CMO_ADMIN_PASSWORD_FILE`, `CMO_APP_PASSWORD_FILE`) over plain environment variables on production hosts.
3. **Run a compatibility and dry-run scan** against the existing store (loopback or internal network only):
```bash
export CMO_MIGRATE_FROM_PASSWORD='<legacy-password>'
cmo compat --addr 127.0.0.1:6379
cmo migrate --from redis://127.0.0.1:6379/0 --dry-run
cmo migrate --from redis://127.0.0.1:6379/1 --dry-run
```
   Confirm `skipped 0` (no unsupported module types) and note total key counts per DB.
4. **Verify disk headroom** on the host volume (`df -h`): ensure at least 2x the dataset size plus `CMO_DISK_GUARD_MIN_FREE_MB` (default `1024` MiB) is free.

## 3. Local Lab Verification (Before Production)

Before touching production, rehearse the drop-in container and queue commands in a local lab:

```bash
docker compose -f deploy/gitgoat/docker-compose.cmo-dropin.yml config --quiet
docker compose -f deploy/gitgoat/docker-compose.cmo-dropin.yml up -d
docker inspect --format '{{.State.Health.Status}}' gitgoat-cmo
```

Verify GitGoat's core command set (strings, hashes, lists, sorted sets, streams, `SELECT 0/1`, `PEXPIRE`) inside the container using the app ACL user (`gitgoat`).

## 4. Zero-Data-Loss Cutover Procedure

1. **Start Cache Me Outside alongside the existing store** using `deploy/gitgoat/docker-compose.cmo-dropin.yml` (internal network `gitgoat-cmo-internal` on pinned subnet `10.242.74.0/24`). Wait for `healthy`.
2. **Initial seed (online, no downtime):**
```bash
export CMO_MIGRATE_FROM_PASSWORD='<legacy-password>'
export CMO_PASSWORD='<new-cmo-app-password>'

# DB 0: cache and queues (includes streams by default)
cmo migrate --from redis://127.0.0.1:6379/0 --to redis://gitgoat@127.0.0.1:6380/0 --batch 200

# DB 1: sessions
cmo migrate --from redis://127.0.0.1:6379/1 --to redis://gitgoat@127.0.0.1:6380/1 --batch 200
```
3. **Maintenance window (brief write pause):**
   - Put GitGoat into brief maintenance / stop the GitGoat app container so no new writes land on the legacy store.
   - Run a **delta re-sync with `--replace`** for DB 0 and DB 1:
```bash
cmo migrate --from redis://127.0.0.1:6379/0 --to redis://gitgoat@127.0.0.1:6380/0 --replace --batch 200
cmo migrate --from redis://127.0.0.1:6379/1 --to redis://gitgoat@127.0.0.1:6380/1 --replace --batch 200
```
   - Trigger `BGSAVE` on the legacy container and archive its `dump.rdb` + `appendonlydir` off-host as a rollback snapshot.
4. **Switch GitGoat configuration:**
   - Attach the GitGoat app container to `gitgoat-cmo-internal`.
   - Update GitGoat's `app.ini` (`[cache]`, `[session]`, `[queue]`) connection strings to point to `gitgoat-cache:6379` with the new `gitgoat` ACL username and password.
   - Start GitGoat and keep the legacy cache container **stopped (not deleted)** as warm rollback.

## 5. Post-Cutover Verification

- [ ] GitGoat web UI loads, existing user sessions stay signed in, and new sign-ins succeed.
- [ ] Repository browse, PR creation, webhook delivery, and background queues drain cleanly.
- [ ] `docker inspect --format '{{.State.Health.Status}}' gitgoat-cmo` reports `healthy`.
- [ ] `INFO memory` and `INFO persistence` show AOF enabled, `maxmemory_policy:noeviction`, and healthy disk headroom.
- [ ] No host port is exposed (`docker port gitgoat-cmo` returns empty).
- [ ] Prometheus/Grafana monitoring scrapes the node agent metrics with zero error spikes.

## 6. Rollback Procedure

If any regression appears after cutover:

1. Stop the GitGoat app container.
2. Start the stopped legacy cache container and verify it responds to `PING`.
3. If sessions or queue items written during the window must be preserved, run `cmo migrate --replace` in reverse from `gitgoat-cache` back to the legacy container for DB 0 and DB 1.
4. Restore the previous `app.ini` connection strings and start GitGoat.
5. Verify sign-in, repo browsing, and queue processing.

## 7. Decommission & Password Rotation

- Keep the stopped legacy container and its backup archive for at least 7 days.
- Rotate `CMO_APP_PASSWORD` and `CMO_ADMIN_PASSWORD` on schedule using secret files and update the vault entry.
- Remove the legacy container and volume only after explicit approval.
