# RailYard Shared Build-Cache Index & Metadata Layer

Cache Me Outside provides an authenticated shared build-cache index and metadata layer inside `cmod` so multi-machine RailYard CI runners can coordinate artifact lookups, prevent thundering-herd duplicate rebuilds with short-lived leases, and run safe LRU/size-cap evictions across memory, local disk, and remote tiers.

## Capabilities

- **Portable metadata index (`build_cache_entries`):** Works on both SQLite and Postgres with lazy schema initialization. Stores artifact `digest`, `size_bytes`, `runner_id`, `machine_id`, `storage_tier` (`memory|disk|remote`), `storage_uri`, `tags`, `ttl_seconds`, `hit_count`, and `last_accessed_at`.
- **Runner locality hints:** Lookups return `local-runner`, `local-machine`, or `remote` when the caller passes its `runner_id` and `machine_id`, letting runners prefer fast local disk/memory hits over network transfers.
- **Thundering-herd build leases (`build_cache_leases`):** Short-lived TTL leases (default 300s, max 3600s) ensure only one runner builds a missing artifact at a time. Concurrent callers receive `409 Conflict` with the active lease holder and expiry timestamp; the holding runner can renew idempotently (`200 OK`) or release early.
- **Coordinated eviction with active-lease protection:** Eviction supports `max_bytes`, `older_than_seconds`, `namespace`, `tier`, and `dry_run`. Entries with an active lease are never evicted (`skipped_leased`). The response includes an exact `manifest` of evicted items (`runner_id`, `machine_id`, `storage_tier`, `storage_uri`, `reason`) so each runner can unlink its local disk-tiered artifacts.

## REST API

All endpoints require authentication (session cookie or `Authorization: Bearer <token>`). Data is strictly scoped to the authenticated account.

| Method & Path | Purpose |
|---|---|
| `PUT /api/build-cache/entries/{namespace}/{key...}` | Register or update artifact metadata (`digest`, `size_bytes`, `runner_id`, `machine_id`, `storage_tier`, `storage_uri`, `tags`, `ttl_seconds`). |
| `GET /api/build-cache/entries/{namespace}/{key...}` | Lookup metadata, increment `hit_count` / `last_accessed_at`, return active lease status and locality hints (`?runner_id=...&machine_id=...`). |
| `GET /api/build-cache/entries` | List and filter entries (`?namespace=...&prefix=...&tier=...&limit=...`). |
| `POST /api/build-cache/leases` | Acquire or renew a short-lived build/write lease (`201 Created`, `200 OK` on same-runner renew, `409 Conflict` if another runner holds it). |
| `DELETE /api/build-cache/leases/{id}` | Release a lease (`?runner_id=...` optional guard). |
| `POST /api/build-cache/evict` | Run coordinated LRU/age/TTL/size-cap eviction (`max_bytes`, `older_than_seconds`, `namespace`, `tier`, `dry_run`). |

## Headless CLI (`cmo build-cache`)

RailYard CI steps can drive the index completely headless using `CMO_SERVER` and `CMO_TOKEN` (no interactive `cmo login` required):

```bash
export CMO_SERVER="https://cachemeoutside.co"
export CMO_TOKEN="cmo_pat_..."

# 1. Check for an existing cached artifact
cmo build-cache get railyard go/linux-amd64/v1.24 \
  --runner "$RY_RUNNER_ID" --machine "$RY_MACHINE_ID" --json

# 2. On miss, acquire a short-lived build lease to prevent duplicate rebuilds
LEASE_ID=$(cmo build-cache lease railyard go/linux-amd64/v1.24 \
  --runner "$RY_RUNNER_ID" --machine "$RY_MACHINE_ID" --ttl 300 --json \
  | jq -r '.lease.id')

# 3. After building and storing the artifact, index its metadata
cmo build-cache put railyard go/linux-amd64/v1.24 \
  --digest "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" \
  --size 41943040 \
  --runner "$RY_RUNNER_ID" --machine "$RY_MACHINE_ID" \
  --tier disk --uri "file:///var/cache/railyard/go-v1.24.tar.zst" \
  --tag go1.24 --tag arch:amd64 --ttl 604800 --json

# 4. Release the lease
cmo build-cache release "$LEASE_ID" --runner "$RY_RUNNER_ID"

# 5. List entries or preview a coordinated size-cap eviction
cmo build-cache list --namespace railyard --prefix go/ --tier disk
cmo build-cache evict --namespace railyard --max-bytes 10737418240 --dry-run --json
```

## Prometheus Metrics

Exposed on the authenticated `GET /api/admin/metrics` endpoint:

- `cmo_build_cache_entries_total` (gauge) — current active indexed entries
- `cmo_build_cache_bytes_total` (gauge) — current total bytes indexed
- `cmo_build_cache_hits_total` (counter) — lookup hits since process start
- `cmo_build_cache_misses_total` (counter) — lookup misses since process start
- `cmo_build_cache_evictions_total` (counter) — entries evicted since process start
- `cmo_build_cache_active_leases` (gauge) — current active non-expired runner leases
