# Cache Me Outside: Engine Parity Matrix & Roadmap

This document tracks Cache Me Outside (CMO) engine, module, and client-compatibility parity against the December 2026 deep-scan baseline so every gap has an explicit owner, current state, and clean-room target.

## 1. Current Baseline vs Target

| Area | Baseline (Dec 2026 scan) | Wave 8 Status | Clean-Room Target |
|---|---|---|---|
| Core commands | 415 / 480 (65 missing) | Core protocol & client-compat fixes + Tcl test suite added | Full command parity via clean-room implementation groups below |
| Server configs | 190 / 228 (38 missing) | Disk-safety & compat configs tracked | Full operational config parity |
| INFO fields | 236 / 281 (45 missing) | Build & persistence markers exposed | Complete observability parity |
| JSON module | 24 / 27 commands | Bundled in `Dockerfile.modules` (`JSON_TAG=1.0.3`), published as `cmo-server-modules` | 100% JSON command parity |
| Bloom / Probabilistic | 8 / 49 commands (Bloom filter) | Bundled in `Dockerfile.modules` (`BLOOM_TAG=1.0.1`) | Add Cuckoo, Count-Min Sketch, Top-K, t-digest (row 144) |
| Search & Vector | 7 / 31 commands + HNSW vectors | Bumped `SEARCH_TAG` to stable `1.3.0`, `vector` alias in entrypoint | Aliases, cursors, spellcheck, synonyms, suggestions, SQL search, native Vector Sets (rows 146–147) |
| Time-Series | 8 / 21 commands (`modules/timeseries`) | Built into base image & loadable via `CMO_MODULES=timeseries` | Compaction rules, `TS.MGET`/`MREVRANGE`, `TS.INFO`, `TS.QUERYINDEX`, `TS.INCRBY`/`DECRBY`, `TS.ALTER` (row 145) |
| SSD / Flash tiering | Large string values only (`src/cmo_hybrid.c`) | String spill + TTL segments + warm restart active | All data types (hash, list, set, zset, stream), admission policy, background compaction |

## 2. Release Modules Image (`cmo-server-modules`)

- **Dockerfile:** `Dockerfile.modules` builds on top of the hardened non-root `cmo-server` image (uid 999, read-only root filesystem, file-based secrets).
- **Pinned stable tags:** `JSON_TAG=1.0.3`, `BLOOM_TAG=1.0.1`, `SEARCH_TAG=1.3.0` (plus in-tree `timeseries.so`).
- **Entrypoint loading:** Set `CMO_MODULES="json bloom search timeseries"` (or include `vector` as a deduplicated alias for `search`).
- **Release pipeline:** `.github/workflows/cmo-release.yml` publishes `cmo-server-modules` alongside `cmo-server`, `cmod`, and `cmo-agent`.
- **Verification:** `deploy/ci/test-modules-image.sh` validates static wiring (`--dry-run`) and executes live hardened container tests for JSON, Bloom, Search/HNSW Vector, and Time-Series commands.

## 3. Client-Compatibility Fixes & Verification

Tracked in `tests/unit/cmo-client-compat.tcl` and wired into CI (`deploy/ci/Dockerfile.server` `tcl` target):

| Item | Behavior | Status |
|---|---|---|
| `READONLY` / `READWRITE` outside cluster mode | Rejects with `ERR This instance has cluster support disabled` when `extended-redis-compatibility yes`; preserves standalone replica redirect when `no` | Fixed & tested (`src/cluster.c`) |
| `LOLWUT` formatting | Consistent `<Name> ver. <version>` spacing across default and versioned outputs | Fixed & tested (`src/lolwut.c`) |
| RESP2 commands after `SSUBSCRIBE` | Rejects non-pubsub commands (`GET`, `SET`, etc.) until `SUNSUBSCRIBE`, while allowing `PING` and `SUNSUBSCRIBE` | Verified & regression-tested |
| `XGROUP CREATE ... ENTRIESREAD` | Supports `MKSTREAM`, `ENTRIESREAD 0`, positive values, `-1`, rejects invalid negative values, and reports `entries-read` in `XINFO GROUPS` | Verified & regression-tested |
| `ACL SETUSER` / `ACL GETUSER` | Consistent structured output (`flags`, `passwords`, `commands`, `keys`, `channels`) | Verified & regression-tested |

## 4. Clean-Room Engine Parity Roadmap (Plan Rows 132–163)

All restricted-license competitor features are implemented strictly clean-room from documented behavior.

### Phase 1: Upstream Engine Sync (Row 132)
- Sync upstream engine commits since 2026-11-23 (`forkless-policy` + INFO fallbacks, `aof-integrity-check`, `tls-groups`).
- Resolve CMO `PH*` vs upstream `PHPATH*` command naming cleanly with backward-compatible aliases and Tcl tests.

### Phase 2: High-Priority Command Families & Modules (P2)
- **Row 133:** Array data type (`AR*` family) with sparse encoding.
- **Row 134:** Set-member expiry (`SEXPIRE`, `SPEXPIRE`, `STTL`, `SPERSIST`, `SADDEX`) extending existing hash-field expiry machinery.
- **Row 135:** Memory-pressure key protection (`BLESS SET/GET/CLEAR/SCAN`) so eviction skips protected keys.
- **Row 136:** Server-side backup lifecycle (`BACKUP START/STATUS/SEAL/LIST/ABORT/CLEANUP`, `backupdirname`, `backup-sealed-ttl`).
- **Row 137:** Built-in hot-key tracking (`HOTKEYS START/STOP`) and key-memory histograms surfaced in INFO and the control plane.
- **Row 138:** Idempotent stream producers (`XIDMPRECORD`, `stream-idmp-*`), `XNACK`, `XCFGSET`, and per-stream stats.
- **Row 142:** Slot hygiene commands (`TRIMSLOTS`, `SFLUSH`, `CLUSTER FLUSHALL`).
- **Row 144:** Probabilistic data structures beyond Bloom (Cuckoo filter, Count-Min Sketch, Top-K, t-digest).
- **Row 145:** Time-series module completeness (compaction rules, multi-key range/get, `TS.INFO`, `TS.QUERYINDEX`, `TS.INCRBY`/`DECRBY`, `TS.ALTER`).
- **Row 146:** Search module completeness (aliases, `FT.ALTER`, cursors, spellcheck, synonyms, suggestions, dictionaries, `PROFILE`/`EXPLAIN`, SQL-style search).
- **Row 147:** Vector Sets module (`VADD`/`VSIM`/`VREM`/`VEMB`/`VLINKS`/`VGETATTR`) complementing HNSW search.
- **Row 156:** Temporary auto-expiring agent databases (72h TTL unless claimed).
- **Rows 159–161:** AI-in-cache primitives: idempotency keys (`AI.IDEMPOTENT`), leased agent task queues (`AI.TASK.*`), adaptive LLM/API throttling (`AI.THROTTLE.*`).

### Phase 3: Additional Command Families, Operations & Tiering (P3–P4)
- **Row 139:** Atomic move & set-cardinality helpers (`ZMOVE`, `BZMOVE`, `ZMOVEMEMBER`, `LMOVEM`, `BLMOVEM`, `SDIFFCARD`, `SUNIONCARD`).
- **Row 140:** Roaring bitmaps (`BITCONVERT`, `BITRANGEINTARRAY`, `BITROAROP`, `bitmap-default-roaring`).
- **Row 141:** Session-local hash field templates (`HIMPORT`) and value `DIGEST` (XXH3).
- **Row 143:** Start-up dataset preload (`preload-file`).
- **Rows 148–155, 157–158:** Scheduled compaction/bgsave cron, command-class thread pools, persisted performance log & key profiler, overload protection / forced eviction thresholds, `REPLTAKEOVER` / multi-source replication, `COMMITAOF`, BYOC data-plane mode, router operational options.
- **Rows 162–163:** Tool-result cache, JSON schema registry/validation, and Postgres query-cache proxy.
- **SSD Tiering & Benchmarks:** Extend `src/cmo_hybrid.c` beyond large strings to hashes, lists, sets, sorted sets, and streams with background log compaction, admission policies, and a reproducible benchmark harness publishing p50/p99 latency and throughput across memory-only vs hybrid-SSD tiers.
