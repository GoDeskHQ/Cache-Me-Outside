# Time series

The `timeseries` module (`modules/timeseries/timeseries.so`, loaded with
`CMO_MODULES="timeseries"`) stores samples as compressed chunks per key.

| Command | Notes |
| --- | --- |
| `TS.CREATE key [RETENTION ms] [ENCODING ..] [CHUNK_SIZE n] [DUPLICATE_POLICY p] [LABELS l v ...]` | |
| `TS.ADD key ts|* value [create options]` / `TS.MADD key ts value ...` | |
| `TS.INCRBY` / `TS.DECRBY key value [TIMESTAMP ts|*] [create options]` | adds to / subtracts from the latest value; replies with the timestamp |
| `TS.ALTER key [RETENTION] [CHUNK_SIZE] [DUPLICATE_POLICY] [IGNORE maxTimeDiff maxValDiff] [LABELS l v ...]` | `LABELS` replaces the whole set (empty `LABELS` clears it) |
| `TS.GET key` / `TS.RANGE` / `TS.REVRANGE key from to [FILTER_BY_VALUE min max] [COUNT n] [AGGREGATION agg bucket]` | |
| `TS.MGET [LATEST] [WITHLABELS | SELECTED_LABELS l ...] FILTER expr ...` | `[key, labels, [ts, value]]` per series |
| `TS.MRANGE` / `TS.MREVRANGE from to [LATEST] [FILTER_BY_TS ts ...] [FILTER_BY_VALUE min max] [WITHLABELS | SELECTED_LABELS l ...] [COUNT n] [[ALIGN a] AGGREGATION agg bucket [BUCKETTIMESTAMP -|+|~] [EMPTY]] FILTER expr ... [GROUPBY label REDUCE reducer]` | |
| `TS.QUERYINDEX filter ...` | matching key names |
| `TS.CREATERULE src dst AGGREGATION agg bucket [alignTimestamp]` / `TS.DELETERULE src dst` | compaction |
| `TS.INFO key [DEBUG]` | `totalSamples`, `memoryUsage`, `firstTimestamp`, `lastTimestamp`, `retentionTime`, `chunkCount`, `chunkSize`, `chunkType`, `duplicatePolicy`, `labels`, `sourceKey`, `rules`, `ignoreMaxTimeDiff`, `ignoreMaxValDiff` (+ `keySelfName`, `Chunks`) |
| `TS.DEL key from to`, `TS.LABEL key label value` | |

Aggregators: `avg sum min max range count first last std.p std.s var.p var.s
twa` (`twa` is the time-weighted average of the samples inside the bucket,
linear between samples). Reducers for `GROUPBY`: the same list without
`first`, `last` and `twa`.

Filters: `l=v`, `l!=v` (also true when the label is absent), `l=` (absent),
`l!=` (present), `l=(a,b)`, `l!=(a,b)`, values may be quoted. All matchers
must hold. A filter made only of negative matchers is accepted (earlier
releases accepted it and existing scripts rely on that).

## Compaction rules

A rule on a source series writes one aggregated sample per closed bucket to
the destination; the bucket timestamp is its start (`align + k × bucket`).
The open (latest) bucket is never written; when a sample lands in a later
bucket the previous one is written. A sample that replaces the latest value
(duplicate policy, `TS.INCRBY`) recomputes the open bucket from the raw
samples. The destination must exist and cannot itself have rules or a
source; deleting the destination removes the rule. Rules, the open bucket
state, `sourceKey` and `IGNORE` settings are saved in RDB (encoding version
2; version 1 files still load) and in AOF rewrite.

## Not implemented

- `LATEST` is accepted but the partial open bucket is not reported.
- Several aggregators in one `AGGREGATION` (`min,avg,max`), `countNaN`,
  `countAll` and `EXCLUDEEMPTY`.
- Rules across cluster slots: source and destination must hash to the same
  slot (use a hash tag).
