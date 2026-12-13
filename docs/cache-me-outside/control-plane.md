# cmod: the Cache Me Outside control plane

`cmod` is a single Go binary (`cmd/cmod`) that serves the JSON API used by the
web app, the CLI and the desktop app.

## Run

    CMO_DATABASE_URL=sqlite://data/cmod.db cmod serve   # migrations run first
    cmod migrate                                         # migrations only
    cmod version

SQLite is the default store; set `CMO_DATABASE_URL=postgres://...` for
Postgres. Any secret can also be read from a file with the `_FILE` suffix
(for example `CMO_STRIPE_SECRET_KEY_FILE`). The server stops gracefully on
SIGTERM/SIGINT.

## Security defaults

- Every response carries CSP, nosniff, X-Frame-Options, Referrer-Policy;
  HSTS is added on TLS (or behind a trusted proxy that reports https).
- `GET /api/health` answers only `{"status":"ok"}`, with `no-store` and
  `noindex, nofollow`.
- Passwords use Argon2id. Browser sessions are HTTP-only cookies and every
  cookie-authenticated write needs the `X-CSRF-Token` returned at login.
  The CLI and desktop app use bearer tokens (`cmo_pat_...`).
- Admin is granted only to the verified `CMO_ADMIN_EMAIL`
  (default `admin@cachemeoutside.co`); `admin@godesk.io` is always a regular
  user here.
- Email two-factor is off by default and turned on at `PUT /api/account/2fa`.
- SMS consent stores the flag, time and IP; the send guard refuses any text
  without it. No SMS provider is configured yet.

## Endpoints

| Area | Endpoints |
|---|---|
| Public | `GET /api/health`, `GET /api/legal/privacy`, `GET /api/legal/terms`, `GET /.well-known/security.txt`, `POST /api/contact`, `POST /api/analytics/event` |
| Auth | `POST /api/auth/register`, `verify-email`, `resend-verification`, `login`, `login/2fa`, `logout` |
| Account | `GET /api/account`, `PATCH /api/account/profile`, `GET/PUT /api/account/2fa`, `GET/POST/DELETE /api/account/tokens`, `GET /api/user/subscriptions` |
| Billing | `GET /api/billing/config`, `POST /api/billing/checkout` (Stripe Checkout), `POST /api/billing/payment-intent` (Elements), `POST /api/billing/nmi/charge` (backup, Collect.js token only), `POST /api/billing/stripe/webhook` |
| Admin | `/api/admin/coupons`, `/api/admin/heatmap`, `/api/admin/crm/leads` (status pipeline, notes, soft delete and `/restore`), `/api/admin/ops`, `/api/admin/users` |
| Instances | `/api/instances` and `/{id}`, `/start`, `/stop`, `/config`, `/metrics`, `/acl-users`, `/keys`; delete needs `?confirm=<name>` |
| Nodes | `POST /api/nodes/heartbeat` (node token) |

## Payments

Stripe is the primary gateway and card data never reaches cmod. NMI is a
backup that stays off unless `PAYMENT_BACKUP_GATEWAY=nmi` and only accepts a
Collect.js `payment_token`. The built-in `GodMode` coupon is 100% off with 10
uses; any valid 100% coupon activates the subscription without a card prompt.
Admins add coupons, change percentages and max uses, and turn codes on or off.

## Encryption at rest

Instances created with `"encrypted": true` get a key from the Encryptoglyph
service (`CMO_ENCRYPTOGLYPH_URL`, `CMO_ENCRYPTOGLYPH_TOKEN`):
`POST /v1/keys` returns a `key_ref` and `DELETE /v1/keys/{key_ref}` destroys it
when the instance is deleted. cmod stores only the reference.

## Provisioning

This batch records desired instance state (the Ledger provisioner). The node
agent that applies it on hosts arrives in a later batch behind the same
interface.

## Web app

The console and marketing site live in `web/` (React and TypeScript, built
with Vite). cmod serves the built files from `CMO_WEB_DIR` (the production
image sets `/srv/web`), so one binary and one container serve both the app and
the API:

- Known app routes return the app shell with 200; any other path returns the
  shell with a real 404 status and the animated 404 page.
- `/api/*` and `/.well-known/*` never fall through to HTML; unknown paths there
  are JSON 404s.
- Hashed files under `/assets/` are cached for a year (immutable); the shell is
  `no-cache`. HTML pages get their own CSP that allows only Stripe and NMI
  Collect.js as outside script sources.
- Brand files (favicons, mascot mark, 404 motif, colour tokens) come from the
  official brand kit; `deploy/ci/check-branding.py` lists each one and blocks any
  other image.

Build and check locally:

    cd web && npm ci && npm run typecheck && npm test && npm run build && npm run check:shell
    sh deploy/ci/cmod-web-smoke.sh ./cmod web/dist   # live smoke against a built cmod

`npm run check:shell` fails the build when the bundle is missing, unbuilt, or
does not render the landing, login and 404 pages. The production image is
`deploy/cmod/Dockerfile`.

## CLI, hosting, node agent and desktop app

See [cli-desktop.md](cli-desktop.md) for the `cmo` CLI, `cmo host` single-server
hosting, `cmo-agent` (desired state from `GET /api/nodes/desired`, observed
health and metrics to `POST /api/nodes/report`), GitGoat self-update and the
Electron desktop app.

## Audit log and metrics

- **Audit log:** `GET /api/admin/audit` (admin only; filters `action` — exact
  or a prefix ending in `.`, e.g. `auth.` — plus `actor`, `before` and
  `limit`). It is append-only and records sign-ins and failed sign-ins, 2FA
  challenges and verifications, profile, 2FA and token changes, coupon and CRM
  changes, and instance create, config, start, stop and delete, ACL and key
  changes. Each entry has the actor, target, result, client IP and a small
  detail object. Passwords, tokens and codes are never recorded.
- **Metrics:** `GET /api/admin/metrics` returns Prometheus text: build info,
  uptime, users, admins, instances by status, instances reporting through an
  agent, audit log size, goroutines, request counts and latency by route
  pattern, and audit events by action. It needs an admin session or the node
  token as a bearer token and is never public.

See [release.md](release.md) for the release workflow and the production stack.

The admin dashboard shows the log under **Audit log** (filter by action group
or actor email, "Load older" pages with `before`). `GET /api/admin/metrics/summary`
is an admin-only JSON view of the same counters (uptime, requests, 4xx/5xx,
busiest routes, users, instances, reporting instances, audit entries) that the
**Platform** page renders as the System metrics panel. The Prometheus text at
`/api/admin/metrics` is unchanged.

## Connecting clients

`GET /api/instances/{id}/connect[?client=NAME&user=USER]` (owner only) returns
the endpoint, a `redis://` or `rediss://` connection string and ready-to-paste
snippets for redis-cli, valkey-cli, ioredis, redis-py, go-redis, Lettuce and
Jedis. The password is never included: every snippet reads `CMO_PASSWORD`.
The endpoint comes from `CMO_INSTANCE_HOST` (may contain `{name}` or `{id}`;
default is the public URL host), `CMO_INSTANCE_PORT` (default 6379) and
`CMO_INSTANCE_TLS` (default true). The instance page in the console shows the
same data in its Connect panel.

## Snapshots

`POST /api/instances/{id}/snapshots` (owner only, audited as
`instance.snapshot`) records a request; only one may be open per instance.
The node agent picks pending requests up from `GET /api/nodes/desired`
(`snapshots`), runs `BGSAVE`, waits up to 30 seconds for it to finish and
reports `completed`, `failed` or `started` (accepted, still running) to
`POST /api/nodes/snapshots/{id}`. Finished snapshots never change.
`GET /api/instances/{id}/snapshots` lists the history.

## Agent memory

See [agent-memory.md](agent-memory.md) for the memory service API, and
[release-hardening.md](release-hardening.md) for auto-update, the exposure
check and the CI guards.
