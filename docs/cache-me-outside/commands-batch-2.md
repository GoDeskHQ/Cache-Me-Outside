# Stream idempotency, XNACK, hot key sessions and slot commands

## Idempotent stream producers

`XADD key [NOMKSTREAM] [IDMP producer-id idempotent-id | IDMPAUTO producer-id] [trim] * field value ...`
adds an entry once per (producer id, idempotent id). While the pair is remembered
a repeated `XADD` adds nothing and replies with the ID of the original entry.
`IDMPAUTO` derives the idempotent id from the field/value pairs. Both need an
automatic ID (`*`).

A stream remembers each idempotent id for `IDMP-DURATION` seconds and at most
`IDMP-MAXSIZE` ids per producer (the oldest is forgotten first). Defaults come
from `stream-idmp-duration` (100) and `stream-idmp-maxsize` (100).

- `XCFGSET key [IDMP-DURATION 1-86400] [IDMP-MAXSIZE 1-10000]` changes them for
  one stream and forgets what was remembered.
- `XIDMPRECORD key producer-id idempotent-id entry-id` re-creates a remembered
  pair for an existing entry (used when the AOF is replayed).
- `XINFO STREAM` shows `idmp-duration`, `idmp-maxsize`, `pids-tracked`,
  `iids-tracked`, `iids-added` and `iids-duplicates` once a stream uses it.
- Saved in RDB files and rebuilt by AOF rewrite. Remembered ids restart their
  duration after a restart. `COPY` and `DUMP` do not carry them.

## XNACK

`XNACK key group <SILENT | FAIL | FATAL> IDS numids id ... [RETRYCOUNT count]`
hands pending entries back to the group without acknowledging them. They can be
claimed at once with `XCLAIM` or `XAUTOCLAIM` whatever the min-idle-time. The
delivery counter goes down by one (`SILENT`), stays (`FAIL`) or is set to the
maximum (`FATAL`); `RETRYCOUNT` sets it. IDs that are not pending are ignored.
The entry keeps its last owner until another consumer claims it. `FORCE` is not
supported.

## Hot key sessions

`HOTKEYS START METRICS count [CPU] [NET] [COUNT k] [DURATION seconds] [SAMPLE ratio]`
clears collected data and tracks the top `k` keys, sampling 1 in `ratio`
accesses, until `HOTKEYS STOP` or until `DURATION` elapses. `STOP` keeps the data
for `HOTKEYS GET`. Keys are ranked by sampled accesses; `CPU` and `NET` choose
what to report and are both measured as accesses. `START` sets
`hotkeys-top-k` and `hotkeys-sampling-percentage`. `SLOTS` is not supported.

## Slot commands (cluster mode)

- `SFLUSH start end [start end ...] [SYNC | ASYNC]` deletes the keys of the
  given slots that this shard serves and replies with the slot ranges flushed.
- `TRIMSLOTS RANGES numranges start end ...` deletes every key in the given
  slots. A primary sends it to its replicas; it can also clean up slots this
  shard no longer serves.
- `CLUSTER MIGRATION STATUS [ID id | ALL]` lists slot migration tasks
  (`id`, `slots`, `source`, `dest`, `operation`, `state`, `last_error`,
  `retries`, `create_time`, `start_time`, `end_time`, `write_pause_ms`).
  `CLUSTER MIGRATION CANCEL <ID id | ALL>` cancels in-progress exports and
  replies with the count. Migrations are started on the source primary with
  `CLUSTER MIGRATESLOTS`; `CLUSTER MIGRATION IMPORT` replies with that command.
