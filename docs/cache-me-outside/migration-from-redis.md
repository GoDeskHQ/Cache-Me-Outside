# Migrating from Redis or Valkey

`cmo migrate` copies keys live from any Redis-compatible server into a Cache Me
Outside instance over RESP. It uses `SCAN` (never `KEYS`), so the source keeps
serving traffic.

## Steps

1. Create the instance and an ACL user in the console, then copy its connection
   string from **Connect**.
2. Put passwords in the environment, not in URLs:

   ```sh
   export CMO_MIGRATE_FROM_PASSWORD='source password'
   export CMO_PASSWORD='target ACL user password'
   ```

3. Dry run to see counts by type:

   ```sh
   cmo migrate --from redis://old-cache.example:6379/0 --dry-run
   ```

4. Copy:

   ```sh
   cmo migrate --from redis://old-cache.example:6379/0 \
     --to rediss://app@your-instance.example:6379 --pattern 'session:*' --batch 100
   ```

## What is copied

| Type | Read | Write |
| --- | --- | --- |
| string | GET | SET |
| hash | HGETALL | HSET |
| list | LRANGE | RPUSH |
| set | SMEMBERS | SADD |
| zset | ZRANGE WITHSCORES | ZADD |

TTLs are preserved with `PTTL` and `PEXPIRE`. Keys already on the target are
left alone unless you pass `--replace`. Streams and module types are reported
as skipped. Keys that expire mid-copy are counted, not errors.

## Flags

| Flag | Default | Meaning |
| --- | --- | --- |
| `--from` | | source `redis://` or `rediss://` URL (db 0-15 in the path) |
| `--to` | | target URL (not needed with `--dry-run`) |
| `--dry-run` | false | count only |
| `--pattern` | `*` | SCAN MATCH pattern |
| `--batch` | 100 | SCAN COUNT |
| `--replace` | false | overwrite existing target keys |
| `--json` | false | machine-readable summary |

## Cutover

Run once to seed, point a canary at the new instance, run again for keys
written since, then switch traffic. Check client parity first with
`cmo compat check`.
