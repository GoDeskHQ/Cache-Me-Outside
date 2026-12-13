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
- **Self-update:** `SELF_UPDATE_ENABLED` in `.env` is the host-level switch for
  automated updates from GitGoat Releases (`cmo self-update`,
  `integration/updater.py --apply`). Leave it `false` until the release path
  has been verified for this host, then set it to `true`.
