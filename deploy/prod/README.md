# Production stack (Traefik)

`docker-compose.yml` runs the three Cache Me Outside services on one host:

| Service | What it does | Reached through |
| --- | --- | --- |
| `cmod` | API and the built web console | Traefik HTTPS router (`CMO_DOMAIN`); `127.0.0.1:18080` for local checks |
| `cmo-server` | Cache engine | The private Compose network; `127.0.0.1:16379` for maintenance |
| `cmo-agent` | Applies desired instance state, reports health and metrics | Outbound to `cmod` only |

## Security defaults

- **No LAN exposure.** No service publishes on a LAN or wildcard address. The
  console is reachable only through Traefik with TLS and HSTS; host ports are
  bound to `127.0.0.1`.
- **Pinned network.** The internal network uses `CMO_SUBNET` (default
  `10.242.64.0/24`). Pick a range that does not overlap `CMO_RESERVED_SUBNETS`;
  CI's compose pin check rejects reserved ranges and unpinned networks.
- **Hardened containers.** Read-only root filesystems, `cap_drop: [ALL]`,
  `no-new-privileges`, non-root users, `tmpfs` for scratch space and log
  rotation.
- **File-mounted secrets.** Every secret is a Compose secret mounted under
  `/run/secrets/` and passed as a `*_FILE` variable, never as an environment value.
- **Real health checks.** `cmod healthcheck` (HTTP `/api/health`), the engine's
  `healthcheck.sh` (authenticated `PING`), and `cmo-agent healthcheck` (a
  reconcile succeeded recently). The agent starts only after both are healthy.

## First start

```sh
cd deploy/prod
cp .env.example .env            # set CMO_DOMAIN, CMO_ADMIN_EMAIL, image tags, subnet
install -d -m 700 secrets
umask 077
openssl rand -hex 32 > secrets/node_token
printf 'cmo_admin\n' > secrets/cmo_admin_user
openssl rand -base64 33 > secrets/cmo_admin_password
printf 'cmo_app\n' > secrets/cmo_app_user
openssl rand -base64 33 > secrets/cmo_app_password
: > secrets/stripe_secret_key    # fill in to enable payments
: > secrets/stripe_webhook_secret
: > secrets/smtp_password         # fill in to send email
cp agent-targets.example.json secrets/agent_targets.json
docker network inspect "${TRAEFIK_NETWORK:-traefik}" >/dev/null   # Traefik must already run on this network
docker compose --env-file .env up -d --wait
```

Sign in at `https://CMO_DOMAIN` with `CMO_ADMIN_EMAIL` (register and verify it
first). Map instance ids to the engine in `secrets/agent_targets.json` once you
create instances.

## Operations

- **Status:** `docker compose ps` shows each service's health.
- **Metrics:** `GET /api/admin/metrics` (Prometheus text) for an admin session,
  or with `Authorization: Bearer <node token>` for a scraper. It is never
  public.
- **Audit log:** `GET /api/admin/audit` (admin only) lists sign-ins, 2FA
  events, admin and coupon changes, and instance changes including deletes.
- **Backups:** stop `cmod` briefly and archive the `cmod-data` volume; the
  engine persists to `server-data`. Secrets are not part of either volume.
- **Upgrades:** set the image tags in `.env` to a released version and run
  `docker compose --env-file .env up -d --wait`. If a service fails its health
  check, put the previous tags back and run the same command.
- **Self-update:** see below.

## Behind an edge proxy

When TLS ends at an upstream edge (its own certificates, plain HTTP to the
house Traefik), add `docker-compose.edge.yml`:

```sh
CMO_COMPOSE_FILES="docker-compose.yml docker-compose.edge.yml"   # in .env
docker compose -f docker-compose.yml -f docker-compose.edge.yml --env-file .env up -d --wait
```

It replaces the HTTPS router with routers on `TRAEFIK_EDGE_ENTRYPOINT`
(default `web`) for `CMO_DOMAIN` and `www.CMO_DOMAIN` (a permanent redirect to
the apex). The edge does the http to https redirect and sets
`X-Forwarded-Proto`; cmod trusts it and sends HSTS.

## Self-update

The `self-updater` service (Compose profile `self-update`) keeps the stack on
the newest GitGoat release:

1. Reads the newest release on `SELF_UPDATE_CHANNEL` (`stable`, or `prerelease` to
   follow release candidates) and skips it if `cmod version` already matches.
2. Verifies `images.txt` against the release `SHA256SUMS` and pulls the three
   images by digest.
3. Copies cmod's data and `.env` to its state volume, writes the new image
   references into `.env` and recreates the services.
4. Verifies: every service healthy, the new version running, and through the
   public URL `/` is 200, `/api/health` is ok and an unknown path is 404.
   On failure it restores the data and `.env`, re-verifies the old release
   and does not retry the failed one.

Enable it:

```sh
umask 077; printf '%s' "<read-only GitGoat token>" > secrets/gitgoat_token
# .env: COMPOSE_PROFILES=self-update, SELF_UPDATE_ENABLED=true,
#       HOST_DEPLOY_DIR=<this folder as the Docker daemon sees it>
docker compose --env-file .env build self-updater
docker compose --env-file .env up -d self-updater
docker compose logs -f self-updater
```

Hold the current release with `SELF_UPDATE_FREEZE=true` or a `self-update/FREEZE`
file. The updater is the only container with the Docker socket.

## Moving to another host

See [docs/hosting-migration.md](../../docs/hosting-migration.md) for why, when
and how to move the production stack to better servers later.
