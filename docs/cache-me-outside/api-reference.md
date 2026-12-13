# Control-plane API reference

All endpoints live under `/api` on your cmod host and answer JSON. Errors are
`{"error": "message"}` with a 4xx or 5xx status.

## Authentication

- **Browser sessions** use the session cookie plus the `X-CSRF-Token` header on writes.
- **Programs** send `Authorization: Bearer cmo_tok_...`. Create tokens under
  Account > API tokens or with `cmo login`.
- `GET /api/session` always answers 200: `{"authenticated": false, "user": null}`
  when signed out, or the account body plus `"authenticated": true`.
- `GET /api/account` answers 401 when signed out.

## Instances

| Method | Path | Notes |
| --- | --- | --- |
| GET | `/api/instances` | `{"instances": [...]}` |
| POST | `/api/instances` | `{"name", "memory_mb", "eviction_policy"}`; 201 with the instance |
| GET | `/api/instances/{id}` | one instance |
| PATCH | `/api/instances/{id}/config` | memory, eviction policy, settings |
| POST | `/api/instances/{id}/start`, `/stop` | lifecycle |
| DELETE | `/api/instances/{id}` | destroys the instance and its key |
| GET | `/api/instances/{id}/metrics` | live usage from the node |
| GET/POST/DELETE | `/api/instances/{id}/acl-users[/{username}]` | ACL users |
| GET/POST/DELETE | `/api/instances/{id}/keys[/{kid}]` | scoped access keys |
| GET | `/api/instances/{id}/connect?user=&client=` | `connection_string`, `password_env`, client snippets |

## Snapshots

| Method | Path | Notes |
| --- | --- | --- |
| POST | `/api/instances/{id}/snapshots` | 202, status `requested` until the node reports |
| GET | `/api/instances/{id}/snapshots` | `{"snapshots": [...]}` |

## Agent memory

| Method | Path | Notes |
| --- | --- | --- |
| GET/POST | `/api/memory/banks` | list or create `{"name", "retention_days"}` |
| PATCH/DELETE | `/api/memory/banks/{bank}` | retention or delete |
| POST | `/api/memory/banks/{bank}/memories` | remember: `kind`, `content`, optional `key`, `tags`, `session`, `ttl_seconds`, `if_match` |
| GET | `/api/memory/banks/{bank}/memories?q=&kind=&tag=&session=&as_of=&limit=` | recall, ranked |
| DELETE | `/api/memory/banks/{bank}/memories/{id}` | forget |
| GET | `/api/memory/banks/{bank}/brief?session=` | status, preferences, decisions, events, counts, locks |
| POST/GET | `/api/memory/banks/{bank}/checkpoints` | save `{"name"}` or list |
| POST | `/api/memory/banks/{bank}/checkpoints/{cid}/restore` | `{"restored", "retired"}` |
| GET | `/api/memory/banks/{bank}/reflect` | health report |
| GET/POST | `/api/memory/banks/{bank}/export`, `/import` | `cmo-memory-v1` JSON |
| POST/GET/DELETE | `/api/memory/banks/{bank}/locks/{name}` | leases for multi-agent work |
| GET | `/api/memory/mcp-tools` | MCP tool manifest |

## Billing

`POST /api/billing/checkout` and `POST /api/billing/payment-intent` start a plan.
Asking for a plan you already have active answers **409** and no coupon use is spent.

## SDKs

- Go: `sdk/go` (`cmo.NewClient`)
- Python: `sdk/python` (`cachemeoutside.api.Client`)
- Node: `sdk/node` (`require('@cachemeoutside/client/api')`)

Each SDK ships an `examples/` recipe for agent memory and connecting.
