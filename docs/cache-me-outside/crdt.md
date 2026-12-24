# Active-active CRDT replication

Cache Me Outside can run several primaries that all accept writes and converge
without a coordinator. Each primary is a region. Writes are applied locally at
once and sent to the other regions, which merge them with conflict-free rules.
Code: `src/crdt/` (`hlc.c`, `merge.c`, `peer.c`). Tests: `tests/unit/crdt.tcl`.

This is a narrow feature. Read the limits below before using it.

## Data types and merge rules

| Data | Commands | Merge rule |
|---|---|---|
| String | `SET`, `SETNX`, `SETEX`, `PSETEX`, `MSET` | last writer wins, ordered by a hybrid logical clock (wall time, logical counter, region id) |
| Counter | `INCR`, `DECR`, `INCRBY`, `DECRBY` | per-region positive/negative counters, summed |
| Set | `SADD`, `SREM` | observed-remove set (an add that a remove did not see survives) |
| Hash | `HSET`, `HMSET`, `HDEL` | last writer wins per field |
| Delete | `DEL`, `UNLINK` | tombstone, ordered by the clock like any other write |

The merge is commutative, associative and idempotent, so regions converge
whatever order updates arrive in, and a repeated update changes nothing. If two
regions write different kinds to the same key at the same time (for example a
string and a counter), the clock decides which kind wins, so the regions still
converge.

While CRDT is enabled, every other write command is rejected with
`ERR command not supported on a CRDT database` (for example `LPUSH`, `ZADD`,
`XADD`, `APPEND`, `EXPIRE`). Reads are not restricted. Administrative commands
(`CONFIG`, `INFO`, `CLIENT`, `ACL`, `SAVE`, `BGSAVE`, `BGREWRITEAOF`,
`FLUSHALL`, `FLUSHDB`, `SELECT`, `REPLICAOF`, `SHUTDOWN`, `DEBUG`, `MODULE`)
still work.

## Configuration

| Option | Default | Meaning |
|---|---|---|
| `crdt-enabled` | `no` | Turn CRDT on for this server. |
| `crdt-region-id` | `1` | This server's region, 1–65535. Every region must use a different id. |
| `crdt-peers` | empty | Comma-separated `host:port` list of the other regions, at most 8. Malformed entries are skipped. |
| `crdt-tombstone-gc-ms` | `60000` | How long a tombstone is kept after every connected peer has been sent all pending updates. |

All four can be changed at runtime with `CONFIG SET`. The peer list is re-read
on every server cron tick.

Example with three regions on one host:

```text
# region 1 (port 7001)
CONFIG SET crdt-enabled yes
CONFIG SET crdt-region-id 1
CONFIG SET crdt-peers "127.0.0.1:7002,127.0.0.1:7003"
# region 2 (port 7002): crdt-region-id 2, crdt-peers "127.0.0.1:7001,127.0.0.1:7003"
# region 3 (port 7003): crdt-region-id 3, crdt-peers "127.0.0.1:7001,127.0.0.1:7002"
```

## Commands

| Command | Purpose |
|---|---|
| `CRDT.APPLY key state` | Merge a serialized state for `key` into this region. Regions send this to each other; clients do not call it. |
| `CRDT.GC` | Drop tombstones that every connected peer has been sent and that are older than `crdt-tombstone-gc-ms`. Returns the number dropped. |
| `CRDT.INFO` | Returns `keys`, `tombstones`, `peers` and `peers_connected`. |

The three commands are registered when the server starts. They have no entry
in `src/commands/*.json`, so `COMMAND DOCS` does not describe them, and CRDT
has no `INFO` section; use `CRDT.INFO`.

## How updates travel

A local write updates the key's CRDT state and queues `CRDT.APPLY` for each
peer. The server opens a plain TCP connection to each peer and writes the
queued commands on every cron tick; replies are read and discarded. A received
`CRDT.APPLY` is applied but not forwarded again, so updates do not loop.
Ordinary replicas of a region receive the same commands through the normal
replication stream.

A region that cannot reach a peer keeps accepting writes. The updates for that
peer wait in memory and are sent when the connection comes back. There is no
full resync or anti-entropy pass: an update is only ever sent to the peers that
were in `crdt-peers` when it was made. A region added later, or a region whose
queue was dropped (see below), does not receive earlier updates until each key
is written again.

## Limits

- Only the data types above. Lists, sorted sets, streams, key expiry and all
  module types are not available on a CRDT database.
- At most 8 peers.
- **The peer link has no authentication and no TLS.** It sends `CRDT.APPLY` on
  a connection that never runs `AUTH`, and it ignores the replies. A peer that
  requires a password (the Cache Me Outside deployment turns the default user
  off) rejects these commands, and the regions silently stop converging. Use it
  only between servers on a private network that allow the default user to run
  `CRDT.APPLY`, and check `CRDT.INFO` on each region.
- The queue to an unreachable peer grows in memory, without a limit, until the
  peer comes back. Changing `crdt-peers` drops every queued update, so change
  it only when the regions are in sync.
- CRDT metadata costs memory per key. The test suite checks it stays under 30
  percent for small keys.
- Not covered by tests yet: `CRDT.APPLY` replay through AOF, more than 8 peers,
  malformed `crdt-peers` values.
