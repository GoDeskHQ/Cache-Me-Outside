# Move, cardinality, bitmap, digest, field-list and protection commands

## Sorted sets

`ZMOVE source destination <MIN | MAX | BYSCORE min max> [COUNT count]` moves the
lowest (`MIN`), highest (`MAX`) or in-range (`BYSCORE`, `(` for exclusive bounds,
`-inf`/`+inf` allowed) members to another sorted set and keeps their scores. `MIN`
and `MAX` move one member unless `COUNT` is given; `BYSCORE` moves every match.
Members that already exist in the destination take the source score. The reply is
an array of `[member, score]` pairs (score is a double in RESP3), or nil when
nothing moved, the source is missing, or source and destination are the same key.

`BZMOVE source destination <MIN | MAX> timeout [COUNT count]` does the same and
blocks while the source is missing. It moves up to `COUNT` members as soon as one
arrives. It replicates as `ZMOVE`.

`ZMOVEMEMBER source destination [NX | XX] MEMBERS num-members member ...` moves
the named members. `NX` moves only members missing from the destination, `XX` only
members already there. Names inside the `MEMBERS` block are always members.

## Lists

`LMOVEM source destination <LEFT | RIGHT> <LEFT | RIGHT> [<COUNT n | EXACTLY n> <OBO | BULK>]`
moves several elements at once. `COUNT` moves up to `n`; `EXACTLY` moves `n` or
nothing (nil). `OBO` pushes elements one at a time, `BULK` inserts them as one
block in their source order. The reply lists the moved elements as they now sit
in the destination. `BLMOVEM` adds a timeout before the options and blocks until
the request can be met; with `EXACTLY` it waits until the list is long enough. It
replicates as `LMOVEM`.

## Sets

`SDIFFCARD numkeys key ... [LIMIT n]` counts members of the first set that are in
none of the others. `SUNIONCARD numkeys key ... [APPROX] [LIMIT n]` counts the
union. `LIMIT` stops counting early. `APPROX` is accepted; the count is always
exact.

## Bitmaps

`BITRANGEINTARRAY key start end [BYTE | BIT] [LIMIT count] [ZEROS]` returns the
offsets of set bits (clear bits with `ZEROS`) inside a range that follows the
`BITCOUNT` rules. `LIMIT` returns the lowest matches; in `BYTE` units the byte
holding the last match is completed so the next page can start at the next byte.

`BITOP` also supports `DIFF` (in X, in none of the others), `DIFF1` (in some of the
others, not in X), `ANDOR` (in X and in some of the others) and `ONE` (in exactly
one source).

`BITCONVERT` and `BITROAROP` are the replication forms of native-bitmap
conversions. Bitmaps are stored as strings on this server: `BITROAROP` applies
`BITOP` semantics and `BITCONVERT` leaves the value as it is. The
`bitmap-default-roaring` option is stored but does not change storage yet.

## Digest

`DIGEST key` returns the 64-bit XXH3 digest of a string value as 16 hex digits,
or nil when the key does not exist.

## Field lists (HIMPORT)

`HIMPORT PREPARE name field ...` defines an ordered field list on the current
connection. `HIMPORT SET key name value ...` replaces `key` with a hash whose
fields are the list, paired with the values in order. `HIMPORT DISCARD name` and
`HIMPORT DISCARDALL` remove lists. Lists are private to the connection and are
dropped on `RESET` and disconnect. `HIMPORT SET` replicates as `DEL` + `HSET`.

## Eviction protection (BLESS)

`BLESS SET key NO-EVICT` protects an existing key from eviction; `BLESS CLEAR key
NO-EVICT` removes it; `BLESS GET key` lists the flags; `BLESS SCAN cursor NO-EVICT
[COUNT n]` iterates protected keys of the current database. `INFO stats` reports
`blessed_keys`.

- Eviction never picks a protected key. If only protected keys are left, writes
  continue until used memory passes 1.25 x `maxmemory`, then the usual OOM error
  applies.
- Protection is dropped when the key is deleted (including `RENAME` and `MOVE`
  sources) and kept when the value is overwritten in place or replaced with
  `RESTORE ... REPLACE`. `FLUSHDB`/`FLUSHALL` clear it and `SWAPDB` moves it.
- It is saved in RDB files, rebuilt by AOF rewrite, and replicated. `DUMP` does
  not include it.
- `BLESS SET` and `BLESS CLEAR` raise `bless` / `unbless` keyspace events.
