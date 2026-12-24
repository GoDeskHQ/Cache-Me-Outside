# Forkless snapshots (`snapshot-mode forkless`)

By default the server writes RDB snapshots the usual way: it forks, and the
child writes the file. On a large dataset with many writes the fork can pause
the server and copy-on-write can double memory use for a while. Cache Me
Outside adds a second way that does not fork: the main thread writes the
snapshot a few keys at a time between commands.

Code: `src/rdb_forkless.c`. Tests: `tests/unit/forkless-snapshot.tcl`.

## How it works

- The snapshot is consistent with the moment it starts, like a forked one.
- On each server cron tick the main thread saves the next slice of keys
  (`snapshot-forkless-slice-keys`, default 64) into a temp file.
- The first time a key that has not been saved yet is written or deleted, its
  old value is saved into the snapshot at once, and then the write goes ahead
  (copy-on-write per key, not per memory page).
- When every key is saved, the footer and checksum are written and synced, and
  only then is the temp file renamed over `dump.rdb`. A crash during the
  snapshot leaves the previous `dump.rdb` in place.
- Before starting, the disk-safety checks (`cmo-disk-*`, see
  [disk safety](disk-safety.md)) must allow a snapshot of the estimated size.
- It works on cluster primaries too.

## Configuration

| Option | Default | Meaning |
|---|---|---|
| `snapshot-mode` | `fork` | `fork` or `forkless`. Changeable at runtime. |
| `snapshot-forkless-slice-keys` | `64` | Keys saved per cron tick (1–1,000,000). Smaller slices keep command latency lower but make the snapshot take longer. |

With `snapshot-mode forkless`, `BGSAVE`, `BGSAVE SCHEDULE` and the automatic
`save` points all use it. Replica full syncs and AOF rewrites are not changed.

## INFO

`INFO persistence` adds:

| Field | Meaning |
|---|---|
| `forkless_snapshot_in_progress` | 1 while a snapshot is running |
| `forkless_snapshot_keys_remaining` | keys not yet saved |
| `forkless_snapshot_cow_keys` | keys saved early because they were about to change |
| `forkless_snapshot_slice_us_max` | longest time one slice took, in microseconds |

## What the tests check

`tests/unit/forkless-snapshot.tcl` checks that the snapshot matches the data at
the start while writes continue, that memory stays under 1.2× the dataset, that
command latency stays bounded with one-key slices, that a crash mid-snapshot
leaves the previous dump loadable, and that it runs on a cluster primary.

## Not the same as the background-thread save

The engine also has the upstream background-thread save
(`bgsave-default-method forkless`, which needs `forkless-infrastructure-enabled
yes` at startup). That one writes from a separate thread. `snapshot-mode
forkless` takes precedence over it when both are set. When `cmo-hybrid-enabled`
or `tiering-enabled` is on, a background-thread save falls back to a fork-based
save and logs why: those features keep values in flash stores that the save
thread must not read while the main thread changes them. `snapshot-mode
forkless` runs on the main thread and is not affected.
