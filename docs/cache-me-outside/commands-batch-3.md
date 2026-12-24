# New options on existing commands

- `SET key value IFDEQ digest` sets only when the current value's `DIGEST`
  matches (never creates the key); `IFDNE digest` sets when it does not match
  (and creates the key when it is missing). Digests are compared without regard
  to case. Like `IFEQ`/`IFNE`, they cannot be combined with `NX`/`XX`.
- `DELEX key [IFEQ v | IFNE v | IFDEQ digest | IFDNE digest]` — the condition is
  now optional. Without one, `DELEX` deletes a key of any type; with one, the key
  must hold a string.
- `ZUNION`, `ZINTER`, `ZUNIONSTORE`, `ZINTERSTORE` accept `AGGREGATE COUNT`: a
  member's score is the sum of the weights of the inputs that contain it (the
  number of inputs when no weights are given). Input scores are ignored.
- `XADD … [KEEPREF | DELREF | ACKED] …` and `XTRIM … [KEEPREF | DELREF | ACKED]`
  choose what trimming does with consumer group references. `KEEPREF` (default)
  trims and leaves pending entries in place. `DELREF` also removes the trimmed
  entries from every group's pending list. `ACKED` trims only entries that every
  group has received and acknowledged; with no groups nothing is trimmed.
- `XREAD` and `XREADGROUP` accept `MAXCOUNT n`: at most `n` entries in total
  across all requested streams. `MAXCOUNT` must be at least `COUNT`.
