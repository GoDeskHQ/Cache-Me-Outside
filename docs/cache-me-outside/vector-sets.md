# Vector sets

The `vectorset` module adds the vector set type: a key holds named elements,
each with a vector and optional JSON attributes, searched by similarity. It is
built by `make` (`modules/vectorset/vectorset.so`), installed in the image as
`/usr/local/lib/cmo/vectorset.so`, and loaded with `CMO_MODULES="vectorset"` or
`loadmodule`. It is separate from the search module (`CMO_MODULES="search"` /
`vector`), which indexes hashes and JSON documents with `FT.*`.

| Command | Reply |
| --- | --- |
| `VADD key [REDUCE dim] (FP32 blob | VALUES n v1 .. vn) element [CAS] [NOQUANT | Q8 | BIN] [EF n] [SETATTR json] [M n]` | 1 added, 0 updated |
| `VSIM key (ELE element | FP32 blob | VALUES n ...) [WITHSCORES] [WITHATTRIBS] [COUNT n] [EPSILON d] [EF n] [FILTER expr] [FILTER-EF n] [TRUTH] [NOTHREAD]` | elements, best first (+ score, + attributes) |
| `VREM key element` | 1 / 0; the key is deleted with its last element |
| `VCARD key` / `VDIM key` / `VISMEMBER key element` | integers (`VDIM` errors on a missing key) |
| `VEMB key element [RAW]` | the stored vector; RAW: type, blob, L2 norm, (int8) scale |
| `VGETATTR key element` / `VSETATTR key element json` | JSON or nil / 1, 0 (an empty string removes) |
| `VLINKS key element [WITHSCORES]` | the element's M nearest neighbours |
| `VRANDMEMBER key [count]` | one element, or up to count (negative count may repeat) |
| `VRANGE key start end [count]` | elements in byte order; bounds `[x`, `(x`, `-`, `+` |
| `VINFO key` | `quant-type`, `vector-dim`, `size`, `max-level`, `vset-uid`, `hnsw-max-node-uid` |

Scores run from 1 (same direction) to 0 (opposite): `(1 + cosine) / 2`.
`EPSILON d` keeps results with score ≥ 1 − d. The default `COUNT` is 10.
Vectors are stored as int8 with a per-vector scale by default (`Q8`), as
float32 (`NOQUANT`) or as sign bits (`BIN`); the first `VADD` fixes the type.
`REDUCE dim` stores a random-sign projection of each vector (seeded from the
key name, so replicas match); queries still use full-size vectors.

## FILTER expressions

`.field` reads a top-level attribute of the element's JSON. Operators:
`+ - * / % **`, `== != > < >= <=`, `and or not` (also `&& || !`), `in [..]`
(or substring `in` for two strings), parentheses, numbers, double-quoted
strings, `true`/`false` (as 1/0) and `null`. An element whose attributes are
missing, not JSON, or lack a field the expression needs is skipped.

## Search is exact

`VSIM` scores every element: results are exact (what `TRUTH` asks for) and
cost O(n × dim) per query. No HNSW graph is kept, so `EF`, `FILTER-EF`, `M`,
`CAS`, `TRUTH` and `NOTHREAD` are accepted for compatibility, `max-level` is
always 0, and `VLINKS` computes the nearest neighbours on demand (one level).
This suits sets up to roughly a hundred thousand elements; an HNSW index is
listed as follow-up work.

Vector sets are saved in RDB, rewritten into the AOF (exact stored vectors via
the internal `VSET._LOAD` command), copied by `COPY`, covered by
`DEBUG DIGEST`, and replicated command by command.
