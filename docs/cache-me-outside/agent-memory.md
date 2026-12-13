# Agent memory service

cmod stores memory for AI agents in **banks**. A bank belongs to one account;
every endpoint is scoped to the signed-in user (session or API token) and
answers 404 for anyone else's bank.

## Memories (S1)

A memory has a **kind** (`fact`, `preference`, `decision`, `event`, `note`,
`status`, `context`), content (up to 16 KiB), optional **key**, tags, session
and TTL.

- **Supersession.** Writing a memory with a key that already has a live memory
  replaces it; the old one stays in history with `superseded_by` set. Writing
  identical content again is a no-op (`duplicate: true`).
- **As-of recall.** `GET .../memories?as_of=UNIX` returns what was live at that
  moment; `history=true` returns everything.
- **Search.** `q` ranks by term matches (key and tag hits count double);
  filters: `kind`, `tag`, `session`, `key`.
- **Session brief.** `GET .../brief[?session=S]` returns the latest `status`
  (the project status snapshot), standing preferences, recent decisions,
  events and context, counts per kind and open locks.
- **Encryption at rest.** Set `CMO_MEMORY_KEY` (or `CMO_MEMORY_KEY_FILE`) and
  content is sealed with AES-256-GCM before it is written.
- **MCP tools.** `GET /api/memory/mcp-tools` describes remember, recall,
  brief, forget and lock as MCP-style tools with JSON Schemas, so an agent
  host can wire them with an API token.

## Conflicts, reflect, import and export, retention (S2)

- `if_match` on a write must name the live memory for that key, otherwise the
  write fails with 409 (two agents editing the same fact).
- `GET .../reflect` reports live, superseded and expired counts, duplicate
  content and keys that churn.
- `GET .../export` and `POST .../import` use the `cmo-memory-v1` JSON format;
  re-importing the same file adds nothing.
- Bank `retention_days` removes superseded memories older than that on
  `POST .../sweep`; expired memories and locks are always removed.

## Artefacts, checkpoints (S3)

- `POST .../artifacts` with `{name, mime, data_base64}` stores up to 512 KiB
  per artefact (50 MiB per bank) under its SHA-256; identical bytes are stored
  once. Downloads are always `application/octet-stream` attachments.
- `POST .../checkpoints` saves a named point in time;
  `POST .../checkpoints/{id}/restore` makes the live set match it again
  (newer memories are retired, missing ones come back).

## Locks and evaluation (S4)

- `POST .../locks/{name}` with `{owner, ttl_seconds}` takes a lease (1-3600 s)
  and returns a token; the same token extends it; others get 409 until it
  expires or `DELETE .../locks/{name}?token=...` releases it.
- `POST .../eval` runs recall test cases (`{query, expect: [ids or keys]}`)
  and reports hit rate and mean reciprocal rank at `k`.

Audited actions: `memory.bank_create`, `memory.bank_update`,
`memory.bank_delete`, `memory.forget`, `memory.export`, `memory.import`,
`memory.restore`, `memory.artifact_delete`.

## CLI and console

    cmo memory create-bank project-a
    cmo memory remember project-a decision "Use Postgres" --key db.engine
    cmo memory recall project-a postgres
    cmo memory brief project-a --session s1
    cmo memory export project-a > backup.json
    cmo memory import project-b < backup.json

The web console has an **Agent memory** page (banks, remember, recall,
forget, counts and the current status).

Not in this release: the engine-side agent primitives and the query-cache
proxy from S4, and a separate agent-context cache beyond the `context` kind
with TTL.
