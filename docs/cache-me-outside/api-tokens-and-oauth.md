# API tokens, CLI parity and the OAuth Authorize page

Cache Me Outside supports three ways for tools to reach its JSON API.

## 1. Admin dashboard API tokens (Global and fine-grained)

Admins manage these at **Admin → API tokens** (`/admin/tokens`) or with `cmo admin-tokens`.

- **Global** tokens (`kind: global`) give full admin API access for direct GoDesk requests.
- **Fine-grained** tokens (`kind: fine`) carry only the chosen `admin:*` scopes: `admin:ops:read`, `admin:users:read`, `admin:audit:read`, `admin:crm:read`, `admin:crm:write`, `admin:coupons:read`, `admin:coupons:write`, `admin:tokens:manage`.
- Admin tokens start with `cmo_adm_`. They stop working if the owner is no longer an admin.
- Only an admin browser session or a Global admin token can mint admin tokens.

## 2. User-account API tokens

Each signed-in user manages these at **Account → Account API tokens** or with `cmo tokens`.

- Tokens start with `cmo_pat_` and are limited to the user's own account.
- Optional scopes: `account:read`, `instances:read`, `instances:write`, `memory:read`, `memory:write`, `monitoring:read`, `billing:read`, `tokens:manage`. No scopes means full access to that account. A `:write` scope includes the matching `:read`.
- User tokens can never carry admin scopes.

## Token handling (both tiers)

- The raw token is shown once, at creation. Only its SHA-256 hash is stored.
- Listings show the label, display prefix, kind, scopes, creator, created, expiry, last-used and revoked times.
- Revoking takes effect immediately; later requests get `401`. Revoked rows stay for audit.

## 3. OAuth 2.0 / plugin Authorize page

Outside websites, plugins and connectors send users to `/oauth/authorize` (authorization code + PKCE, `S256` required).

- The page is branded Cache Me Outside and shows the app name, the signed-in account, the requested scopes and the return host, with **Authorize** and **Deny**.
- Signed-out visitors are sent to sign in and returned to the same request.
- `POST /oauth/token` (also `POST /api/v1/oauth/token`) exchanges the code plus `code_verifier`, or rotates a refresh token (`grant_type=refresh_token`). Codes are single-use and expire after 5 minutes; access tokens last 1 hour.
- Users register apps (client id + https redirect URIs, or http on localhost) under **Account → Apps you registered**, and revoke access under **Account → Connected apps** or `cmo apps revoke GRANT_ID`. Revoking invalidates the app's tokens immediately.
- When Citidel (central identity) ships, the same branded consent contract can be backed by Citidel.

## API conventions

- Every `/api/...` route is also available as `/api/v1/...`.
- `/api/v1/health` answers the same minimal health body as `/api/health`.
- Mutating `POST` requests accept an `Idempotency-Key` header; a retry with the same key and body replays the stored response (`Idempotency-Replayed: true`), and the same key with a different body returns `409`.
- API routes are rate limited per token, session or IP (600 requests per minute) and answer `429` with `Retry-After` and `RateLimit-*` headers.
- Token listings accept `limit` (max 100) and `offset`.
- `/openapi.json`, `/swagger`, `/docs`, `/metrics`, `/debug` and source maps stay unavailable.

## CLI

```
cmo tokens list|create|revoke [--json]
cmo admin-tokens list|create|revoke [--json]
cmo apps [list|revoke GRANT_ID] [--json]
```

The CLI authenticates with the saved login, or with `CMO_SERVER` plus `CMO_TOKEN` (or `CMO_API_TOKEN`).
