# Arrays, set-member expiry and BACKUP

Cache Me Outside adds three features for parity with current Redis-compatible
servers: an array data type, per-member expiry on sets, and hot backups built
from the append-only file.

## Array type (`AR*` commands)

The array type ships as the `array` module (`modules/array/array.so`, built by
`make` and installed next to `timeseries.so` in the image). Load it with
`loadmodule /usr/local/lib/cmo/array.so` or `MODULE LOAD`.

An array maps a 64-bit index (0 to 2^64-1) to a string. Gaps cost nothing.
`ARLEN` is the highest set index + 1; `ARCOUNT` the number of set slots.
Removing the last element deletes the key. `TYPE` reports `cmo-array`.

| Command | Reply |
| --- | --- |
| `ARSET key index value [value ...]` (consecutive indexes) | newly filled slots |
| `ARMSET key index value [index value ...]` | newly filled slots |
| `ARGET key index` / `ARMGET key index [index ...]` | value or nil |
| `ARLEN key` / `ARCOUNT key` | integer, 0 when missing |
| `ARDEL key index [index ...]` / `ARDELRANGE key start end [start end ...]` | slots deleted |
| `ARGETRANGE key start end` (start > end reverses; at most 1,000,000) | values, nil for holes |
| `ARINSERT key value [value ...]` | last index written |
| `ARRING key size value [value ...]` (writes at cursor mod size, truncates to size) | last index written |
| `ARNEXT key` | next insert index, 0 when missing, nil when exhausted |
| `ARSEEK key index` | 1, or 0 when the key is missing |
| `ARSCAN key start end [LIMIT n]` | `[index, value]` pairs of set slots |
| `ARGREP key start end <EXACT s | MATCH s | GLOB p | RE p> ... [AND | OR] [LIMIT n] [WITHVALUES] [NOCASE]` (`-` / `+` bounds) | indexes, or `[index, value]` |
| `AROP key start end <SUM | MIN | MAX | AND | OR | XOR | MATCH v | USED>` | aggregate (nil when no numeric values) |
| `ARINFO key [FULL]` | map: count, len, next-insert-index, slices, directory-size, super-dir-entries, slice-size |
| `ARLASTITEMS key count [REV]` | the last positions before the insert cursor |

Indexes above 2^63-1 are returned as big numbers (bulk strings on RESP2).
`RE` uses POSIX extended regular expressions; `GLOB` uses shell patterns.
Arrays are saved in RDB, rewritten into the AOF, copied by `COPY`, covered by
`DEBUG DIGEST`, and replicated command by command.

Differences from the reference behaviour:
- Storage is an ordered radix tree keyed by index, not slices with a sparse /
  dense switch. `array-slice-size`, `array-sparse-kmax` and `array-sparse-kmin`
  are accepted but not used; `ARINFO` reports a 4096 slice size and counts
  slices that hold elements.
- Commands carry the `@read`/`@write` and `@fast`/`@slow` ACL categories; there is
  no separate `@array` category, and keyspace events use the module class
  (`d`), not `a`.

## Set-member expiry

| Command | Reply per member |
| --- | --- |
| `SEXPIRE` / `SPEXPIRE` / `SEXPIREAT` / `SPEXPIREAT key time [NX | XX | GT | LT] MEMBERS n member ...` | -2 no member/key, 0 condition not met, 1 set, 2 removed (time in the past) |
| `STTL` / `SPTTL` / `SEXPIRETIME` / `SPEXPIRETIME key MEMBERS n member ...` | -2, -1 no deadline, or the value |
| `SPERSIST key MEMBERS n member ...` | -2, -1, 1 |
| `SADDEX key [MNX | MXX] [EX s | PX ms | EXAT s | PXAT ms | KEEPTTL] MEMBERS n member ...` | 1 if anything changed, else 0 |

`SADDEX` without an expiry option clears the deadlines of the given members;
`KEEPTTL` keeps them; `MNX` / `MXX` apply only when none / all of the members
exist. A time in the past removes the members.

How it works: each database keeps a side table of member deadlines, so set
encodings and the RDB value format are unchanged. On a primary, any access to a
set first removes its expired members, and a cron pass reclaims members of keys
nobody touches. Removals are replicated as `SREM` (the key as deleted when it
becomes empty); writes are replicated with absolute times (`SPEXPIREAT`,
`SADDEX ... PXAT`). Replicas never expire members themselves, so a replica can
show an expired member until the primary's `SREM` arrives.

Deadlines are dropped with the key (DEL, expiry, overwrite, FLUSHDB/FLUSHALL),
move with `SWAPDB`, follow a member through `SMOVE`, and are cleared when a
member is removed and added again. They are saved in an RDB auxiliary field per
database (`cmo-sexpire-<db>`, skipped by readers that do not know it) and as
`SPEXPIREAT` commands by AOF rewrite. Keyspace events: `sexpire`, `spersist`,
`sexpired` (class `s`).

Not carried over: `RENAME`, `MOVE`, `COPY`, `DUMP`/`RESTORE` and the `*STORE`
commands do not copy member deadlines.

## BACKUP

| Subcommand | Effect |
| --- | --- |
| `BACKUP START` | Start a backup (needs `appendonly yes` and an empty or missing `<dir>/<backupdirname>`) |
| `BACKUP STATUS` | Map: `state`, `error`, `start_time`, `end_time` |
| `BACKUP SEAL` | Complete the backup and write its manifest |
| `BACKUP LIST` | Absolute paths: the base while incrementing; base, increments and manifest when sealed |
| `BACKUP ABORT` | Stop a running backup (state `failed`, error `aborted`) |
| `BACKUP CLEANUP` | Delete the files of a sealed or failed backup (state `idle`) |
| `BACKUP HELP` | Help text |

States: `idle` → `pending` → `snapshotting` → `incrementing` → `sealed`, and
`failed` from the running states.

The files are hard links to the multi-part AOF files, so no data is copied:
`START` runs an AOF rewrite (or uses one already running) and links the new
base file; `SEAL` flushes and fsyncs the AOF, links the increment files that
follow the base, switches the server to a fresh increment file so the linked
ones never change again, and writes `appendonly.aof.manifest` into the backup
directory. A second AOF rewrite while the backup is incrementing fails it.
`backup-sealed-ttl` > 0 deletes a sealed backup that many seconds after
`SEAL`. `INFO persistence` shows `backup_in_progress`. The backup state is
kept in memory only: after a restart `BACKUP STATUS` is `idle` and the files
stay on disk.

Restore with `preload-file aof:/path/to/backupdir/appendonly.aof.manifest`
(or `rdb:/path/to/file.rdb`). At startup only that file is loaded, and a load
failure aborts startup. With `appendonly yes` an AOF rewrite follows, so the
server's own AOF contains the preloaded data.
