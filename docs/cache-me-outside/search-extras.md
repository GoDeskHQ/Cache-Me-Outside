# Search extras: status and options

Full-text and vector search (`FT.*`) come from the upstream valkey-search
module (BSD-3), built in `Dockerfile.modules` at the pinned `SEARCH_TAG`
(currently `1.3.0`, the latest release, published 2026-11-18) and loaded with
`CMO_MODULES="search"` (or `vector`). Cache Me Outside does not carry its own
search code. Vector sets (`V*`) are a separate GoDesk module; see
[vector-sets.md](vector-sets.md).

Status of the requested search features in valkey-search 1.3.0, from its
public README, `docs/commands` and release notes (checked 2026-12-22):

| Feature | valkey-search 1.3.0 | How to get it in Cache Me Outside |
| --- | --- | --- |
| `FT.CREATE`, `FT.SEARCH`, `FT.INFO`, `FT.DROPINDEX`, `FT._LIST` | yes | Available today |
| `FT.AGGREGATE` | yes (since 1.1.0) | Available today |
| Cursors (`WITHCURSOR`, `FT.CURSOR READ/DEL`) | yes (new in 1.3.0) | Available with the current pin |
| TEXT fields, BM25 scoring, stemming | yes (1.2.0 / 1.3.0) | Available today |
| TAG, NUMERIC, VECTOR (HNSW / FLAT), JSON documents | yes | Available today (JSON needs `CMO_MODULES="json search"`) |
| `FT.HYBRID` (text + vector ranking) | yes (new in 1.3.0) | Available with the current pin |
| Aliases (`FT.ALIASADD/DEL/UPDATE`) | no | Needs code in the search module |
| `FT.ALTER` | no | Needs code in the search module |
| `FT.SPELLCHECK`, dictionaries (`FT.DICTADD/DEL/DUMP`) | no | Needs code in the search module |
| Synonyms (`FT.SYNUPDATE/SYNDUMP`) | no | Needs code in the search module |
| Suggestions (`FT.SUGADD/SUGGET/SUGDEL/SUGLEN`) | no | Needs code in the search module, or a small separate GoDesk module (suggestions are stored independently of indexes) |
| `FT.PROFILE`, `FT.EXPLAIN`, `FT.EXPLAINCLI` | no | Needs code in the search module |
| SQL-style search | not mentioned | Would be a GoDesk layer (e.g. in `tools/sql`) translating to `FT.SEARCH` / `FT.AGGREGATE` |

valkey-search 1.3.0 states that it needs Valkey core 9.1.0 or later; the
modules image build (`deploy/ci/test-modules-image.sh`) is the check that the
Cache Me Outside engine satisfies its module API needs.

## Options

1. **Keep the pin** (`1.3.0` is the latest release): cursors, `FT.HYBRID`
   and the 1.3.0 TEXT/TAG/NUMERIC improvements are already in reach; just
   document them for customers.
2. **Contribute upstream** the missing commands (aliases and `FT.ALTER` are
   the most requested by existing clients), then bump `SEARCH_TAG`.
3. **GoDesk add-on modules** for features that do not touch the index
   internals: suggestions (`FT.SUG*`) and dictionaries (`FT.DICT*`) can live in
   a separate module without forking valkey-search. Aliases, `FT.ALTER`,
   spellcheck, synonyms and `FT.PROFILE/EXPLAIN` need index internals and are
   best done upstream.

Nothing in this list was built in this phase: the module is an upstream build
and changing it means either an upstream contribution or a maintained fork,
which is a product decision.
