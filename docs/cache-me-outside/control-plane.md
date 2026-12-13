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
  (default `admin@cachemeoutside.io`); `admin@godesk.io` is always a regular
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
