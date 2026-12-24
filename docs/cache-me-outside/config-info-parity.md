# Config and INFO parity options

These server options and INFO fields keep Cache Me Outside compatible with
clients, tools and dashboards that expect them. Each option works with
`CONFIG GET`, `CONFIG SET` (unless marked startup-only) and `CONFIG REWRITE`.

Some options tune features that are not built yet. They are accepted, stored
and rewritten now so existing config files load unchanged, and they take effect
when the feature lands. INFO fields for features that are not built yet report
`0`.

## Options that change behaviour now

| Option | Default | Range | Effect |
| --- | --- | --- | --- |
| `slowlog-entry-max-argc` | `32` | 2 and up | Arguments kept per command log entry (slow, large-request and large-reply logs). The last kept argument says how many were dropped. |
| `slowlog-entry-max-string-len` | `128` | 1 and up | Bytes kept per logged argument; the rest is summarised as `... (N more bytes)`. |
| `tls-groups` | empty (library default) | OpenSSL groups list, e.g. `X25519:P-256` | Key-exchange groups offered by TLS. An unknown group is refused and the previous TLS setup stays in use. |
| `tls-expected-peer-name` | empty (off) | Space-separated DNS names; a leading dot matches any subdomain; IP addresses are refused | On outgoing server-to-server TLS (replication, cluster bus, MIGRATE) the peer certificate must match one of the names. |
| `off-cpu-tracking` | `yes` | yes/no | Counts event loop cycles, and slow commands, whose wall time exceeded CPU time by 10 ms or more. |
| `cluster-compatibility-sample-ratio` | `0` | 0-100 | Percent of commands checked on a standalone server for keys in different hash slots. Counted in `cluster_incompatible_ops`. |
| `cluster-bus-port-protected-mode` | `no` | yes/no, startup-only | A cluster node refuses to start unless `tls-cluster` protects the cluster bus. |
| `repl-rdb-channel` | `no` | yes/no | Alias of `dual-channel-replication-enabled`. |
| `maxmemory-eval-scripts` | `0` | bytes | Alias of `maxmemory-scripts`: memory budget for scripts cached by EVAL, evicted least recently used first. |

## Options stored for features that are not built yet

| Option | Default | Range | Used by |
| --- | --- | --- | --- |
| `io-threads-client-types` | `all` | any of `normal`, `replica`, `primary` (`master`), `replication`, `replica-compressed`, `primary-compressed`, `replication-compressed`, `all` | Per-client-kind I/O thread routing |
| `hash-min-template-entries`, `hash-max-template-entries` | `0` | 0 and up | Shared hash field templates |
| `hash-rdb-load-min-template-entries`, `hash-rdb-load-max-template-entries`, `hash-rdb-load-template-disassembly-threshold` | `0` | 0 and up | Templates on RDB load |
| `array-slice-size` | `4096` | power of two, 256-65536 | Array type (the `array` module stores elements in an ordered radix tree and reports a fixed 4096 slice size; see [data-types-lifecycle.md](data-types-lifecycle.md)) |
| `array-sparse-kmax`, `array-sparse-kmin` | `10`, `5` | 0-65536 | Array type sparse/dense switch (no dense encoding) |
| `bitmap-default-roaring` | `no` | yes/no | Native roaring bitmap storage (bitmaps are strings today) |
| `stream-idmp-duration` | `100` | 1-86400 seconds | Idempotent stream producers |
| `stream-idmp-maxsize` | `100` | 1-10000 | Idempotent stream producers |
| `stream-stats` | `no` | yes/no | Per-stream statistics |
| `key-memory-histograms` | `no` | yes/no | Key memory histograms |
| `lookahead` | `16` | 1 and up | Command lookahead |
| `aof-load-corrupt-tail-max-size` | `0` | bytes | AOF corrupt-tail recovery |
| `repl-compression-max-latency` | `100` | ms | Replication compression flush latency |
| `replica-full-sync-buffer-limit` | `0` | bytes | Replica buffer during RDB-channel sync |
| `cluster-slot-migration-handoff-max-lag-bytes` | `1mb` | bytes | Slot migration hand-off |
| `cluster-slot-migration-write-pause-timeout` | `10000` | ms | Slot migration hand-off |
| `cluster-slot-migration-max-archived-tasks` (hidden) | `32` | 0 and up | Slot migration history |
| `cluster-slot-migration-sync-buffer-drain-timeout` (hidden) | `60000` | ms | Slot migration drain |
| `config-rewrite-source-aware` (hidden) | `no` | yes/no | CONFIG REWRITE source handling |
| `lazyexpire-nested-arbitrary-keys` (hidden) | `yes` | yes/no | Lazy expiry inside MULTI/scripts |

## INFO fields

| Section | Field | Meaning |
| --- | --- | --- |
| server | `atomicvar_api` | Atomic variable implementation (`c11-builtin`) |
| server | `redis_mode` | Shown instead of `server_mode` when `extended-redis-compatibility` is on |
| clients | `active_clients` | Clients (not replication links) that sent a query in the last 512 ms |
| memory | `used_memory_peak_time` | Unix time `used_memory_peak` was reached |
| memory | `used_memory_scripts_eval_lru` | Memory of scripts cached by EVAL (the `maxmemory-eval-scripts` budget) |
| memory | `mem_replica_full_sync_buffer` | Replica-side buffer during a dual-channel full sync |
| memory | `mem_cluster_slot_migration_input_buffer`, `_peak`, `mem_cluster_slot_migration_output_buffer` | Slot import/export client memory, and the import peak |
| memory | `used_memory_hash_templates`, `mem_clients_normal_shared`, `mem_clients_normal_unshared` | `0`: templates are not built; replies are copied, never shared with the keyspace |
| persistence | `rdb_saves_consecutive_failures` | Failed RDB saves since the last successful one |
| persistence | `aof_cmd_duration` | Microseconds spent in data-changing commands while AOF is on, since the last rewrite or load (replay estimate) |
| persistence | `backup_in_progress` | `1` while a `BACKUP` is pending, snapshotting or incrementing |
| stats | `expired_keys_active`, `expired_subkeys`, `expired_subkeys_active` | Keys expired by the active cycle; hash fields expired (same as `expired_fields`); hash fields expired by the active cycle |
| stats | `slowlog_commands_count`, `slowlog_commands_time_ms_sum`, `slowlog_commands_time_ms_max` | Commands written to the slow log and their run time |
| stats | `total_client_processing_events`, `eventloop_cycles_with_clients_processing` | Query buffer passes, and event loop cycles that processed one |
| stats | `avg_pipeline_length`, `avg_pipeline_length_sum`, `avg_pipeline_length_cnt` | Commands run per query buffer pass |
| stats | `eventloop_off_cpu_events`, `slow_command_off_cpu_events` | See `off-cpu-tracking` |
| stats | `cluster_incompatible_ops` | Shown when `cluster-compatibility-sample-ratio` is above 0 |
| stats | `total_net_repl_uncompressed_bytes`, `total_net_repl_decompressed_bytes` | Raw replication bytes sent through compression (primary), and produced by decompression (replica) |
| stats | `blessed_keys` | Keys protected with `BLESS ... NO-EVICT` (all databases) |
| stats | `hash_templates`, `hash_template_keys` | `0` until shared hash field storage lands |
| replication (replica) | `master_current_sync_attempts`, `master_total_sync_attempts` | Connection attempts since the link last went down, and in total |
| replication (replica) | `master_link_up_since_seconds` | Seconds the current link has been up |
| replication (replica) | `total_disconnect_time_sec` | Seconds spent disconnected from the primary, including the current outage |
| replication (replica) | `replica_full_sync_buffer_size`, `replica_full_sync_buffer_peak` | Dual-channel full sync buffer, current and peak |
| replication (replica) | `master_client_io_thread` | I/O thread currently serving the primary link |
| debug | `allocator_allocated_lua` | Bytes the Lua VM reports in use. `allocator_active_lua`, `allocator_resident_lua` and `allocator_frag_bytes_lua` are `0`: Lua shares the main allocator arena |

Field and option names follow the wire-compatible names that clients and
dashboards already query. `redis_mode` and the `master_*` fields are protocol
identifiers, not product names.

## Options wired in B5

`backup-sealed-ttl` (seconds after `BACKUP SEAL` before the backup is deleted, `0` keeps it), `backupdirname` (backup directory under `dir`, startup-only) and `preload-file` (`rdb:<path>` or `aof:<manifest>`, loaded instead of the dataset at startup; failure aborts startup) are now used. See [data-types-lifecycle.md](data-types-lifecycle.md).
