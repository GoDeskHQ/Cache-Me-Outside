# Config

Runtime settings come from two places:

- `deploy/valkey.conf`, copied into the image at `/etc/cache-me-outside/valkey.conf`
- `deploy/.env`, passed into the container and used by the entrypoint

Passwords are not in the config file. The entrypoint writes `/tmp/cmo-users.acl` on each start.

## Environment

| Variable | Default | Role |
| --- | --- | --- |
| `CMO_ADMIN_USER` | `admin` | Full ACL user |
| `CMO_ADMIN_PASSWORD` | required | Admin password |
| `CMO_APP_USER` | `app` | Application user |
| `CMO_APP_PASSWORD` | required | App password, must differ from admin |
| `CMO_BIND_ADDRESS` | `127.0.0.1` | Host address published by Compose |
| `CMO_HOST_PORT` | `6379` | Host port |
| `CMO_PORT` | `6379` | Port inside the container |
| `CMO_MAXMEMORY` | `256mb` | `maxmemory` |
| `CMO_MAXMEMORY_POLICY` | `allkeys-lru` | Eviction policy |
| `CMO_CONTAINER_MEMORY` | `512m` | Docker memory limit. Keep it at least twice `CMO_MAXMEMORY` |
| `CMO_CPUS` | `1.0` | Compose CPU cap |
| `CMO_IO_THREADS` | `1` | CMO `io-threads`. `1` is the main thread only |
| `CMO_REPLICAS` | `2` | Sentinel data replicas, not counting the primary |
| `CMO_SENTINELS` | `3` | Sentinel processes. Quorum is a majority unless `CMO_SENTINEL_QUORUM` is set |
| `CMO_SENTINEL_DOWN_AFTER_MS` | `5000` | How long Sentinel waits before calling a primary down |
| `CMO_SENTINEL_FAILOVER_TIMEOUT` | `60000` | Sentinel failover timeout. CMO's own default is 180s |
| `CMO_SENTINEL_ANNOUNCE_HOSTNAMES` | `no` | `yes` makes replicas announce hostnames and turns on Sentinel hostname resolution. The default stores IPs |
| `CMO_SENTINEL_MEMORY` | `128m` | Memory limit for a Sentinel container |
| `CMO_SENTINEL_CPUS` | `1.0` | CPU cap for a Sentinel container. `0.25` or less can put Sentinel into TILT |
| `CMO_CLUSTER_PRIMARIES` | `3` | Initial cluster primaries. Minimum 3 |
| `CMO_CLUSTER_REPLICAS` | `1` | Replicas per primary |
| `CMO_CLUSTER_NODE_TIMEOUT` | `5000` | `cluster-node-timeout` |
| `CMO_ANNOUNCE_IP` | empty | Address other hosts use. Required for `./up.sh node`. Never `0.0.0.0` |
| `CMO_CONTAINER_BIND` | `0.0.0.0` | Address the process binds **inside** the container |
| `CMO_ENV_FILE` | `deploy/.env` | Env file used by the scripts and by Compose. Set this when the file is outside the repo |
| `CMO_NETWORK_ALIAS` | `cache-me-outside` | DNS name on `proxy-net`. `redis` and `valkey` are refused |
| `CMO_BENCH_OUT_DIR` | `deploy/results` | Directory for `bench.sh` reports |
| `CMO_BENCH_USER` | `app` | `admin` runs the benchmark as the admin user so it can `CONFIG` |
| `CMO_PROJECT` | `cache-me-outside` | Compose project name. Test scripts default to `cmo-test` |
| `CMO_NETWORK` | `cache-me-outside` | Docker network name for networks this tooling creates |
| `CMO_NAME_PREFIX` | `cache-me-outside` | Container and volume name prefix. The standalone container is this prefix |
| `CMO_PRODUCTION_PROJECT` | `cache-me-outside` | Name test scripts refuse unless `--i-know` is passed |
| `CMO_SUBNET` | derived | IPv4 CIDR of the Compose network. Always pinned. See below |
| `CMO_REPL_USER` | unset | Optional replication user. Unset uses admin |
| `CMO_REPL_PASSWORD` | unset | Required when `CMO_REPL_USER` is set |
| `CMO_SENTINEL_USER` | unset | Optional Sentinel auth user. Unset uses admin |
| `CMO_SENTINEL_PASSWORD` | unset | Required when `CMO_SENTINEL_USER` is set |
| `CMO_CLUSTER_USER` | unset | Optional user for `valkey-cli --cluster`. Unset uses admin. This is not the cluster bus |
| `CMO_CLUSTER_PASSWORD` | unset | Required when `CMO_CLUSTER_USER` is set |

`CMO_CONTAINER_BIND` is not in the example env file. It has to be an address inside the container network namespace so published ports and `proxy-net` work. It is not the host bind. Host exposure is only `CMO_BIND_ADDRESS`.

`CMO_PROJECT`, `CMO_NETWORK`, and `CMO_NAME_PREFIX` default to `cache-me-outside` for a normal `./up.sh`. The standalone container name stays `cache-me-outside` and its volume stays `cache-me-outside-data`. Sentinel and cluster containers are prefixed: `cache-me-outside-primary`, `cache-me-outside-replica-N`, `cache-me-outside-sentinel-N`, and `cache-me-outside-cluster-N`. Setting the prefix to `cmo` would also rename the standalone container, so leave the default unless the whole project should move.

Test scripts (`smoke.sh`, `sentinel-failover.sh`, `cluster-scale-test.sh`) force `cmo-test` when those three are unset, and they refuse to run when any of them equals `CMO_PRODUCTION_PROJECT` or `cache-me-outside` unless you pass `--i-know`. `./down.sh` stops containers for the project it was given and keeps volumes unless `--volumes` is passed. Deleting volumes for the default project also requires `--i-know` or an explicit `CMO_PROJECT`. `--remove-orphans` is off unless you pass it. A test run therefore does not remove a coexisting default-project container or its volume.

`CMO_SUBNET` is the IPv4 subnet of the Compose network this project creates, and the network is always pinned to one. When it is unset the production project uses `10.242.64.0/24` and every other project gets a stable `10.242.N.0/24` (N from 65 to 127) derived from its project name, so two projects can run side by side. Docker's built-in address pools are never used for these networks. On a busy host they can hand out a `192.168.x.0/20` range that overlaps the LAN and cuts containers off from it. Set `CMO_SUBNET` to any free IPv4 CIDR, prefix `/8` through `/28`, to override the default. Ranges inside `CMO_RESERVED_SUBNETS` are refused. It defaults to `192.168.0.0/16` (LANs) and `172.16.0.0/12` (Docker's default pools); set it to a space-separated list to reserve more. The subnet is not applied to an external `proxy-net`.

Optional ACL users must differ from each other and from admin and app, including the passwords. Leave them unset to keep using admin. The Helm chart reads the same variables from optional Secret keys (`repl-user`, `repl-password`, `sentinel-user`, `sentinel-password`, `cluster-user`, `cluster-password`). A missing key leaves that variable unset.

`CMO_CONTAINER_MEMORY` should stay above `CMO_MAXMEMORY`. The process also needs memory for client buffers, the AOF, and fork-based snapshots.

Allowed eviction policies: `allkeys-lru`, `allkeys-lfu`, `allkeys-random`, `volatile-lru`, `volatile-lfu`, `volatile-random`, `volatile-ttl`, `noeviction`.

## Persistence

`deploy/valkey.conf` turns on both:

- AOF, `appendfsync everysec`, directory `/data/appendonlydir`
- RDB snapshots: 1 change after 3600s, 100 changes after 300s, 10000 changes after 60s, file `/data/dump.rdb`

On startup CMO loads the AOF when it is enabled, because that is the more complete history. The volume keeps both.

## Process defaults that are not env vars

- `protected-mode yes`
- `daemonize no` (logs go to stdout)
- `stop-writes-on-bgsave-error yes`
- graceful stop: Compose sends SIGTERM and waits 20 seconds

Extra `valkey-server` arguments can be appended to `docker run` / the Compose `command:`. The entrypoint forwards `"$@"` after its own flags.

## Compatibility options and INFO fields

Options and INFO fields added for client and dashboard compatibility, and the ones stored for features that are not built yet, are listed in [config-info-parity.md](config-info-parity.md).
