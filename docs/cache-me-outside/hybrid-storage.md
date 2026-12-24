# DRAM + flash hybrid storage

Large string values can live in a flash log while the key, TTL, and an 8-to-12 byte locator stay in DRAM. This is a cache tier. RDB and AOF still store the real bytes, and the flash file is truncated every time the process starts.

It is off unless both of these are set:

```
cmo-hybrid-enabled yes
cmo-hybrid-file /var/lib/cache-me-outside/hybrid.dat
```

`cmo-hybrid-min-value` (default 4096, minimum 64) is the smallest string, in bytes, that spills. `cmo-hybrid-max-bytes` (default 1 GiB) caps the log. When the log is full, further values stay in DRAM.

A value spills only after the command that wrote it has been propagated and no other reference holds the object. The next read copies it back into DRAM. `INFO cmo_hybrid` reports spill and promotion counts.

The layout is original to this tree. It is not CacheLib's Navy or BigHash format.

## Cold collections

Hashes, lists, sets, sorted sets and streams can spill too. Set
`cmo-hybrid-cold-seconds` (default 0 = strings only) to the idle time, in
seconds, after which a collection may move to flash; with an LFU eviction
policy, a key qualifies when its access counter has decayed to 0. A cron pass
samples 16 keys per database per tick and spills cold collections whose
serialized size is at least `cmo-hybrid-min-value`. Hashes with field TTLs and
module types stay in DRAM, and nothing spills while a fork child or forkless
snapshot is running.

The collection is stored in RDB object encoding; the keyspace keeps a 13-byte
locator that records the type, so `SCAN ... TYPE` works without reading flash.
Any command that looks the key up loads the whole collection back into DRAM
first. RDB, AOF rewrite and full sync write the real collection.
`OBJECT ENCODING`, `MEMORY USAGE` and `DEBUG DIGEST-VALUE` describe the
locator while a key is spilled (as for strings).

## Log compaction

Deleted or promoted values leave dead bytes in the log. Besides compacting when
the log is full, the cron pass compacts when dead bytes reach
`cmo-hybrid-compact-ratio` percent of the file (default 50, 0 = only when full)
and at least 1 MiB is dead. Compaction runs on the main thread.

`INFO cmo_hybrid` adds `cmo_hybrid_object_spills`,
`cmo_hybrid_object_promotions`, `cmo_hybrid_cron_compactions` and
`cmo_hybrid_cold_seconds`. `deploy/bench-hybrid.sh` compares a memory-only and
a hybrid server on the same data (throughput and p50/p99 latency).
