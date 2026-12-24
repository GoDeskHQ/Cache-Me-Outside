# Security defaults

This is a home-lab cache on a LAN, not an Internet-facing service. The defaults assume the Docker host is reachable by people and devices you trust, and that the port is still authenticated.

## Authentication

The built-in `default` user is reset at start: disabled, no password, no `nopass` flag, no commands. New connections are unauthenticated. `PING` without `AUTH` returns `NOAUTH`.

`protected-mode yes` stays on. CMO's protected mode blocks non-local clients when the default user has `nopass`. Resetting that user clears `nopass`, so clients on the Docker bridge can connect, and they still cannot run commands until they authenticate.

There is no password in git. `deploy/cache-me-outside.env.example` contains the text `replace-with`, and the entrypoint refuses to start if a password is missing, shorter than 16 characters, a placeholder, or shared by both users.

## Users

| User | Commands |
| --- | --- |
| `default` | Disabled |
| app (`CMO_APP_USER`) | `+@all -@dangerous -@admin`, plus an explicit deny for `FLUSHALL`, `FLUSHDB`, `DEBUG`, `CONFIG`, `KEYS`, `SHUTDOWN`, module load, ACL changes, replication, migrate, restore, sort, failover, `BGSAVE`, `BGREWRITEAOF`, `SAVE`, `MONITOR`, `SYNC`, and `PSYNC` |
| admin (`CMO_ADMIN_USER`) | `+@all` |

The app user can `SET`, `GET`, `DEL`, `PING`, `SCAN`, and the usual structure commands. It cannot read `INFO` (`INFO` is in `@dangerous`) and cannot change config. Use the admin user for `INFO`, `CONFIG`, snapshots, replication, and cluster administration.

On Sentinel processes the app user is also allowed a short list of read-only discovery commands (`SENTINEL GET-PRIMARY-ADDR-BY-NAME` and the replica/sentinel listings) so a sentinel-aware client can find the primary. Those command names are not registered on data nodes, so the data-node ACL does not list them. `SENTINEL FAILOVER` and the other Sentinel admin subcommands stay denied. Cluster clients can run `CLUSTER SLOTS` and `CLUSTER NODES` (those are not admin commands). `CLUSTER MEET`, `CLUSTER SETSLOT`, and the other admin cluster commands stay denied.

Replicas and cluster nodes authenticate replication as the admin user (`masteruser` / `masterauth`), unless `CMO_REPL_USER` and `CMO_REPL_PASSWORD` are set. That replication user is limited to `PSYNC`, `SYNC`, `REPLCONF`, `PING`, `CLIENT SETNAME`, and `INFO`. Sentinel uses admin unless `CMO_SENTINEL_USER` and `CMO_SENTINEL_PASSWORD` are set. That user can run the failover commands Sentinel sends (`REPLICAOF`, `CONFIG REWRITE`, `CLIENT KILL`) and the pub/sub commands for the hello channel on the data nodes, so the Sentinels can find each other. On a Sentinel process the same user can run the peer commands (`PING`, pub/sub hello, `SENTINEL is-master-down-by-addr`). Cluster tooling uses admin unless `CMO_CLUSTER_USER` and `CMO_CLUSTER_PASSWORD` are set. That account can run `SELECT`, `MIGRATE`, `RESTORE`, `RESTORE-ASKING`, `CLUSTER`, `ASKING`, and `FUNCTION DUMP` / `FUNCTION LIST` / `FUNCTION RESTORE`, which is what moving slots and adding a primary actually send. The cluster bus is not an ACL user. Each optional name and password must differ from admin, app, and the other optional accounts. Unset means admin.

Those passwords stay in the container environment and in a mode `0600` ACL file under the runtime directory, not in the image and not in git. A Sentinel whose runtime directory is its data volume also stores the auth lines Sentinel rewrites into `cmo-sentinel.conf` on that volume. Treat the Sentinel volume like the env file. Each start rewrites `auth-user`, `auth-pass`, `sentinel-user`, and `sentinel-pass` from the current environment and leaves the learned replica lines in place, so changing the password and restarting the container picks up the new secret without deleting the volume.

`enable-debug-command` stays at its CMO default, `no`, so `DEBUG` is refused for every user, including admin. The app ACL also removes `DEBUG`, which still applies if an operator later turns the command on.

Give application containers the app user only. Keep the admin password for operators.

## Network

- Host publish address defaults to `127.0.0.1`. `deploy/up.sh` exits if it is `0.0.0.0`, `::`, or `*`.
- Inside the container the process binds `0.0.0.0` so the Docker published port and an optional `proxy-net` attachment work. That bind is not a host bind.
- The Compose service sets `no-new-privileges` and a memory cap.
- The server process runs as uid 999, not root.

Do not put this port on the public Internet. If you set `CMO_BIND_ADDRESS` to a LAN IP, clients on that LAN can attempt `AUTH`. Passwords still have to hold.

## What is not in this setup

TLS is available but off by default. Set `CMO_TLS_CERT`, `CMO_TLS_KEY` and `CMO_TLS_CA` to turn it on (`CMO_TLS_PORT`, default 6380). Add `CMO_TLS_ONLY=yes` to close the plaintext port and `CMO_TLS_MTLS=yes` to require client certificates. Replication and the cluster bus then use TLS as well. `deploy/tls-gen.sh` creates a private CA and certificates for testing.

The default setup still has one shared app user. For one credential per client, create scoped, expiring keys with `deploy/api-key.sh create --scope ro|rw` (each key is its own ACL user and can be revoked alone). Replication, Sentinel and cluster tooling run as their own users when `CMO_REPL_USER`, `CMO_SENTINEL_USER` and `CMO_CLUSTER_USER` are set. `deploy/acl-audit.sh` records ACL denials. See [roadmap](roadmap.md) for what is still open.
