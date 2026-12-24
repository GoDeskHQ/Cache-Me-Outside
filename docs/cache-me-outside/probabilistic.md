# Probabilistic data types

The `probabilistic` module adds four sketch types: Cuckoo filters (`CF.*`),
Count-Min Sketches (`CMS.*`), Top-K (`TOPK.*`) and t-digests (`TDIGEST.*`). It
is built by `make` (`modules/probabilistic/probabilistic.so`), installed in the
image next to `timeseries.so` and `array.so`, and loaded with
`loadmodule /usr/local/lib/cmo/probabilistic.so` or `CMO_MODULES="probabilistic"`.

Bloom filters (`BF.*`) stay in the separate bloom module built by
`Dockerfile.modules`. The two modules can be loaded together; their command
names do not overlap.

All four types are saved in RDB, rewritten into the AOF, copied by `COPY`,
covered by `DEBUG DIGEST` and replicated command by command. Writes are
deterministic, so a replica or an AOF replay builds byte-identical values
(Top-K decay uses a hash of the item and bucket state, not a random number).
Floating-point replies are bulk strings (`"0.5"`, `"inf"`, `"-inf"`, `"nan"`).

## Cuckoo filter

| Command | Reply |
| --- | --- |
| `CF.RESERVE key capacity [BUCKETSIZE 1-255] [MAXITERATIONS 1-65535] [EXPANSION 0-32768]` | OK; `ERR item exists` if the key exists |
| `CF.ADD key item` / `CF.ADDNX key item` | 1 added (ADDNX: 0 if probably present); creates a 1024-capacity filter when missing |
| `CF.INSERT key [CAPACITY n] [NOCREATE] ITEMS item ...` | per item 1 added, -1 full |
| `CF.INSERTNX key [CAPACITY n] [NOCREATE] ITEMS item ...` | per item 1 added, 0 present, -1 full |
| `CF.EXISTS key item` / `CF.MEXISTS key item ...` | 1 / 0 (0 for a missing key or another type) |
| `CF.COUNT key item` | stored copies (can over-count) |
| `CF.DEL key item` | 1 one copy removed, 0 not found |
| `CF.INFO key` | `Size`, `Number of buckets`, `Number of filters`, `Number of items inserted`, `Number of items deleted`, `Bucket size`, `Expansion rate`, `Max iterations` |
| `CF.SCANDUMP key iterator` / `CF.LOADCHUNK key iterator data` | dump / restore in chunks; the final dump reply is `[0, nil]` |

Defaults: bucket size 2, 20 iterations, expansion 1, up to 32 extra
sub-filters. Fingerprints are 8 bits, so the false-positive rate is about
bucket size × 2 / 256. Capacity is rounded up to a power of two buckets.
Deleting an item that was never added can remove another item's fingerprint.
The `SCANDUMP` chunk format is specific to this module.

## Count-Min Sketch

| Command | Reply |
| --- | --- |
| `CMS.INITBYDIM key width depth [CELL_SIZE 1|2|4|8]` | OK |
| `CMS.INITBYPROB key error probability [CELL_SIZE n]` | OK (width = ceil(2 / error), depth = ceil(log2(1 / probability))) |
| `CMS.INCRBY key item increment [item increment ...]` | new minimum count per item; refused as a whole on counter overflow |
| `CMS.QUERY key item ...` | minimum count per item |
| `CMS.MERGE dest numkeys src ... [WEIGHTS w ...]` | OK; all sketches must exist and share width, depth and cell size |
| `CMS.INFO key` | `width`, `depth`, `count`, `cell size` |

`CELL_SIZE` (default 4 bytes) sets the counter ceiling (2^(8 × size) − 1).
Increments and weights are integers; increments must be ≥ 0.

## Top-K

| Command | Reply |
| --- | --- |
| `TOPK.RESERVE key k [width depth decay]` | OK (defaults width 8, depth 7, decay 0.9) |
| `TOPK.ADD key item ...` | per item: the item pushed out of the top k, or nil |
| `TOPK.INCRBY key item increment ...` | same, increments 0-100000 |
| `TOPK.QUERY key item ...` | 1 if the item is in the top k |
| `TOPK.COUNT key item ...` | estimated counts (deprecated upstream; kept for compatibility) |
| `TOPK.LIST key [WITHCOUNT]` | items by estimated count, highest first |
| `TOPK.INFO key` | `k`, `width`, `depth`, `decay` |

Top-K uses HeavyKeeper counters and a min-heap of the k heaviest items. Which
item is pushed out on a tie depends on hashing, so the exact expulsion order
in third-party examples is not reproduced.

## t-digest

| Command | Reply |
| --- | --- |
| `TDIGEST.CREATE key [COMPRESSION n]` | OK (default 100) |
| `TDIGEST.ADD key value ...` | OK; the key must exist |
| `TDIGEST.MERGE dest numkeys src ... [COMPRESSION n] [OVERRIDE]` | OK; creates `dest` when missing |
| `TDIGEST.RESET key` | OK |
| `TDIGEST.QUANTILE key q ...` / `TDIGEST.CDF key value ...` | values / fractions (`nan` when empty) |
| `TDIGEST.RANK key value ...` / `TDIGEST.REVRANK key value ...` | integers; -1 outside on the near side, observation count on the far side, -2 when empty |
| `TDIGEST.BYRANK key rank ...` / `TDIGEST.BYREVRANK key rank ...` | values; `inf` / `-inf` past the end |
| `TDIGEST.MIN key` / `TDIGEST.MAX key` | exact minimum / maximum |
| `TDIGEST.TRIMMED_MEAN key low high` | mean of the values between the two quantiles |
| `TDIGEST.INFO key` | `Compression`, `Capacity`, `Merged nodes`, `Unmerged nodes`, `Merged weight`, `Unmerged weight`, `Observations`, `Total compressions`, `Memory usage` |

The digest keeps up to `6 × compression + 10` buffered points, then merges
them into centroids with the arcsine scale function. Queries read a merged
copy and never change the stored value.

Internal commands `CMS._LOAD`, `CMS._SETCOUNT`, `TOPK._LOAD`,
`TOPK._LOADITEM` and `TDIGEST._LOAD` exist only so AOF rewrite can recreate
exact state; do not call them directly.
