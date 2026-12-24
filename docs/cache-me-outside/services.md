# Companion services

Small standard-library Python services that sit next to a Cache Me Outside
node. Each one has a runnable entry point, environment configuration, a health
check, systemd units under `deploy/systemd/`, and tests that run against a
real local server when `src/valkey-server` has been built (they skip
otherwise).

| Service | Entry point | Listens | Health |
| --- | --- | --- | --- |
| REST / HTTPS command API | `tools/rest/cmo_rest.py` | `CMO_REST_LISTEN` (default `127.0.0.1:8079`) | `GET /health` (process), `GET /ready` (upstream answers, else 503), `--check` exit code |
| Memcached text-protocol bridge | `tools/memcached/mc_bridge.py` | `MC_LISTEN` (default `127.0.0.1:11211`) | `MC_HEALTH_LISTEN` → `GET /health` (503 when the upstream is down), `--check` exit code |
| Point-in-time restore | `tools/pitr/pitr.py` | CLI (one-shot) | `pitr.py check <dir>` validates a restored AOF directory (exit 1 on problems) |

## REST API

```
CMO_UPSTREAM=127.0.0.1:6379 CMO_REST_LISTEN=127.0.0.1:8079 python3 tools/rest/cmo_rest.py
```

`POST /` with `["SET","k","v"]`, `POST /pipeline` with up to 100 commands,
`GET /GET/k`. Auth is `Authorization: Bearer base64url(user:password)` for a
per-key ACL user, so the server's ACL decides what each key may run.
Blocking and connection-state commands are refused. Settings can also come
from a JSON file named by `CMO_REST_CONFIG`. Put TLS in front with a reverse
proxy.

## Memcached bridge

```
MC_LISTEN=127.0.0.1:11211 MC_HEALTH_LISTEN=127.0.0.1:11212 CMO_UPSTREAM=127.0.0.1:6379 \
  python3 tools/memcached/mc_bridge.py
```

Supports `get/gets`, `set/add/replace/append/prepend`, `delete`, `incr/decr`,
`touch`, `flush_all` (only with `MC_ALLOW_FLUSH=1`), `version`, `quit`. Keys
are stored as `<MC_PREFIX><key>` strings (flags in a sibling key). `CAS` is
not supported (`gets` returns 0). `CMO_USER` / `CMO_PASS_FILE` authenticate to
the server.

## Point-in-time restore

Needs `aof-timestamp-enabled yes` on the source node.

```
python3 tools/pitr/pitr.py /data/appendonlydir /restore/appendonlydir 2026-12-01T10:00:00Z
python3 tools/pitr/pitr.py check /restore/appendonlydir
```

Start a stopped or scratch node with `appenddirname` pointing at the restored
copy. A sealed `BACKUP` directory (B5) is also a valid source.

## Still library-only

`tools/objtier`, `tools/semcache`, `tools/sql`, `tools/serverless` and
`tools/operator` are libraries with unit tests; turning them into services is
listed as remaining work in the B9 packet.
