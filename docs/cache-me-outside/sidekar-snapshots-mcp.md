# SideKar: Project Status Snapshots, MCP Server, Key Management & Autosave

SideKar extends Cache Me Outside's agent memory control plane (`cmod`) with four
capabilities designed for local-first and self-hosted coding agents:

1. **Per-project status snapshot cache** with TTL, freshness age, and stale flags.
2. **Signed webhook invalidation** using HMAC-SHA256 and replay-window enforcement.
3. **Authenticated MCP JSON-RPC 2.0 endpoint** (`POST /api/mcp`) and headless CLI hooks (`cmo sidekar connect` / `cmo sidekar bridge`).
4. **Encryptoglyph-managed memory keys** with seamless local fallback, key rotation, and deterministic nightly autosave.

---

## 1. Per-Project Status Snapshot Cache

Instead of re-polling repositories, CI pipelines, and live health checks on every
agent turn, SideKar caches a structured status snapshot per project scoped to
the authenticated user.

### Fields

| Field | Description |
|---|---|
| `project` | Project identifier (`[A-Za-z0-9][A-Za-z0-9_.:/-]{0,127}`) |
| `open_prs` | Count of open pull requests |
| `last_green_commit` | Last commit SHA with green CI |
| `live_version` | Currently deployed version or release tag |
| `health` | Health state (e.g. `healthy`, `degraded`, `down`, `unknown`) |
| `metadata` | Arbitrary JSON object (up to 64 KiB) |
| `ttl_seconds` | Cache lifetime in seconds (default `300`, max `2592000`) |
| `updated_at` | Unix timestamp of last update |
| `expires_at` | Unix timestamp when the snapshot becomes stale |
| `freshness_age_seconds` | Seconds elapsed since `updated_at` |
| `stale` | `true` once `now >= expires_at` or after explicit invalidation |

Stale snapshots remain readable with `"stale": true` so agents can still inspect
the last known state while triggering a refresh.

### Authenticated REST API

- `PUT /api/snapshots/{project}` — Create or update a project snapshot.
- `GET /api/snapshots/{project}` — Read one snapshot (updates hit/stale/miss metrics).
- `GET /api/snapshots` — List all snapshots owned by the caller with `count` and `stale_count`.
- `POST /api/snapshots/{project}/invalidate` — Mark a snapshot stale immediately.
- `DELETE /api/snapshots/{project}` — Delete a snapshot.

### Headless CLI

```bash
cmo snapshot set cache-me-outside \
  --open-prs 1 \
  --commit 15c4a8a91 \
  --version v0.1.0-rc.7 \
  --health healthy \
  --ttl 600 \
  --meta '{"branch":"unstable"}'

cmo snapshot get cache-me-outside --json
cmo snapshot list
cmo snapshot invalidate cache-me-outside
cmo snapshot delete cache-me-outside
```

For headless automation and scheduled jobs, the CLI accepts `CMO_SERVER` and
`CMO_TOKEN` environment variables in addition to saved `cmo login` credentials.

---

## 2. Signed Webhook Invalidation

`POST /api/webhooks/snapshots/invalidate` marks matching project snapshots stale
immediately when a repository push, pull request, release, or deploy completes.

### Configuration

| Variable | Description |
|---|---|
| `CMO_SNAPSHOT_WEBHOOK_SECRET` (or `_FILE`) | Default HMAC-SHA256 signing secret |
| `CMO_SNAPSHOT_WEBHOOK_SECRETS` (or `_FILE`) | Optional per-source secrets: `gitgoat=secret1,deploy=secret2` |
| `CMO_SNAPSHOT_WEBHOOK_REPLAY_SECONDS` | Replay tolerance window for `X-CMO-Timestamp` (default `300`) |

If no signing secret is configured for the webhook source, the endpoint returns
`503 Service Unavailable` and never accepts unsigned requests.

### Signature & Replay Verification

- Accepted signature headers (constant-time HMAC-SHA256):
  - `X-CMO-Signature-256`
  - `X-GitGoat-Signature-256`
  - `X-Hub-Signature-256`
- Accepts `sha256=<hex>` or raw `<hex>` computed over the raw request body, or
  over `<X-CMO-Timestamp>.<body>` when `X-CMO-Timestamp` (unix seconds) is sent.
- Source selection uses `X-CMO-Webhook-Source` or `?source=<name>`.
- Project names are extracted from `project`, `projects[]`, `repository.name`,
  and `repository.full_name`.
- Every accepted and rejected webhook delivery is recorded in the audit log under
  `snapshot.webhook_invalidate`.

---

## 3. Authenticated MCP Server Endpoint

`POST /api/mcp` exposes a JSON-RPC 2.0 Model Context Protocol endpoint behind
standard `cmod` authentication (session cookie or `Authorization: Bearer cmo_pat_...`).
Unauthenticated requests always receive `401 Unauthorized`.

### Supported JSON-RPC Methods

- `initialize`
- `ping`
- `notifications/initialized`
- `tools/list`
- `tools/call`

### Exposed Tools

| Tool | Purpose |
|---|---|
| `memory_recall` | Search/recall memories with `query`, `kind`, `tag`, `session`, `key`, `as_of`, `history` |
| `memory_write` | Write a typed memory (keyed writes supersede; `if_match` enforces optimistic locking) |
| `memory_supersede` | Explicitly supersede a keyed live memory |
| `memory_brief` | Load a session brief (status, preferences, recent decisions/events, locks) |
| `memory_conflict_check` | Check whether a key's live memory ID matches `expected_id` |
| `memory_checkpoint` | Save, list, or restore named bank checkpoints |
| `snapshot_get` | Read a project status snapshot |
| `snapshot_set` | Create or update a project status snapshot |
| `snapshot_list` | List all project status snapshots |
| `snapshot_invalidate` | Mark a project status snapshot stale |

### Headless Agent Wiring

Generate an HTTP MCP config snippet or a stdio-to-HTTP bridge config for any
MCP-compatible coding agent:

```bash
# Direct HTTP MCP config snippet
cmo sidekar connect --server https://cachemeoutside.co --token-env CMO_TOKEN

# Stdio-to-HTTP bridge config snippet (uses cmo sidekar bridge)
cmo sidekar connect --format stdio --server https://cachemeoutside.co --token-env CMO_TOKEN
```

The generated config never contains the token itself. It refers to the
environment variable named by `--token-env` (default `CMO_TOKEN`) with
`${NAME}`, which the MCP client expands from its own environment:

```json
{
  "mcpServers": {
    "sidekar": {
      "type": "http",
      "url": "https://cachemeoutside.co/api/mcp",
      "headers": {
        "Authorization": "Bearer ${CMO_TOKEN}"
      }
    }
  }
}
```

With `--format stdio`, the bridge process always reads `CMO_TOKEN` and
`CMO_SERVER`, so the env block maps them from the variable you chose
(here `--token-env SIDEKAR_PAT`):

```json
{
  "mcpServers": {
    "sidekar": {
      "command": "cmo",
      "args": ["sidekar", "bridge", "--server", "https://cachemeoutside.co"],
      "env": {
        "CMO_SERVER": "https://cachemeoutside.co",
        "CMO_TOKEN": "${SIDEKAR_PAT}"
      }
    }
  }
}
```

`--token-env` must be a plain variable name (letters, digits and `_`, not
starting with a digit).

---

## 4. Encryptoglyph-Managed Memory Keys & Rotation

SideKar supports two encryption-at-rest providers for agent memories, with
automatic local fallback:

1. **Encryptoglyph KEK envelope encryption (`enc:eg1:`)** — enabled when
   `CMO_ENCRYPTOGLYPH_URL` and `CMO_ENCRYPTOGLYPH_KEY_ID` (and
   `CMO_ENCRYPTOGLYPH_TOKEN` / `_FILE`) are set. Each memory record is sealed
   with a fresh 32-byte AES-256-GCM DEK wrapped via
   `POST /v1/keys/{key_id}/wrap` and unwrapped via
   `POST /v1/keys/{key_id}/unwrap`.
2. **Local AES-256-GCM (`enc:v1:`)** — used when only `CMO_MEMORY_KEY` (or
   `CMO_MEMORY_KEY_FILE`) is configured, and retained as a transparent read
   fallback when migrating existing memories onto Encryptoglyph.

### Re-Wrapping & Key Rotation

Re-wrap all stored memories (including history) under the active key provider:

```bash
cmo memory rotate-key            # rotate all banks owned by the caller
cmo memory rotate-key --bank dev # rotate one bank
```

REST API: `POST /api/memory/rotate-key` with optional `{"bank": "<name>"}`.

---

## 5. Nightly Autosave

`cmo memory autosave` creates a timestamped checkpoint on each selected bank,
exports memories in deterministic sorted order (`cmo-sidekar-autosave-v1`), and
optionally seals the output bundle with AES-256-GCM when `CMO_AUTOSAVE_KEY` (or
`--encrypt-key-env`) is set:

```bash
# Example 11:00 PM nightly cron entry
0 23 * * * CMO_SERVER=https://cachemeoutside.co CMO_TOKEN=... CMO_AUTOSAVE_KEY=... \
  cmo memory autosave --all --out /var/backups/sidekar/autosave-$(date +\%Y\%m\%d).json --json
```

---

## 6. Prometheus Metrics

Internal Prometheus metrics on the authenticated `GET /api/admin/metrics`
endpoint include:

- `cmo_sidekar_snapshots_total` — gauge of cached project snapshots.
- `cmo_sidekar_snapshots_stale` — gauge of currently stale project snapshots.
- `cmo_sidekar_snapshot_hits_total{result="hit|stale|miss"}` — snapshot lookup counter.
- `cmo_sidekar_snapshot_invalidations_total{source="api|webhook|mcp"}` — snapshot invalidation counter.
- `cmo_sidekar_mcp_calls_total{method="...",tool="...",status="ok|error"}` — MCP JSON-RPC call counter.
