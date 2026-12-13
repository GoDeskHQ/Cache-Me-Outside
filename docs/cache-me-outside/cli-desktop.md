# Cache Me Outside CLI, server hosting, node agent and desktop app

## cmo CLI

`cmo` talks to a cmod control plane over HTTPS (plain HTTP is accepted only for
`localhost`/`127.0.0.1`).

```sh
cmo login --server https://cmo.example.com --email you@example.com   # password prompt (no echo)
echo "$PASSWORD" | cmo login --server https://cmo.example.com --email you@example.com --password-stdin
cmo whoami
cmo instances list
cmo instances create orders --memory 512 --eviction allkeys-lru --encrypted
cmo instances inspect orders
cmo instances config orders --memory 1024 --set maxmemory-samples=10
cmo instances metrics orders --json
cmo instances acl orders add app-reader --rules "+@read ~app:*"
cmo instances keys orders add --scope rw --prefix app: --ttl-days 30
cmo instances stop orders && cmo instances start orders
cmo instances delete orders          # asks you to type the instance name
cmo logout                           # revokes the token on the server, then removes it locally
```

Login asks the server for an API token (`issue_token`) and handles the emailed
sign-in code when two-factor sign-in is on. The token is stored in
`~/.config/cmo/credentials.json` (directory 0700, file 0600; `CMO_CONFIG_DIR`
overrides the directory). `cmo` refuses to read a credentials file that other
users can read, and it never prints the token. ACL passwords and access-key
secrets are shown once, as in the web console.

### Connecting and compatibility

    cmo instances connect orders --client redis-py   # connection string + snippet
    cmo instances connect orders --user app --json   # all clients, machine-readable
    cmo instances snapshot orders                    # request a BGSAVE snapshot
    cmo instances snapshots orders                   # snapshot history
    CMO_PASSWORD=... cmo compat check --addr cache.example.com:6379 --tls --user app

`cmo compat check` is read-only. It runs PING, HELLO 3 (RESP3), INFO server,
COMMAND COUNT, CLIENT SETNAME, ACL WHOAMI, MODULE LIST and CLUSTER INFO, then
prints the engine, version, protocol, TLS and cluster mode with a pass/fail
line per check. It exits non-zero when a check fails. Pass the password with
`CMO_PASSWORD` or `--password-stdin`; it is never a flag.

## Hosting the control plane on a Linux server

```sh
cmo host init --dir /opt/cache-me-outside --public-url https://cmo.example.com --admin-email admin@example.com [--with-agent]
sudo install -m 644 /opt/cache-me-outside/cache-me-outside.service /etc/systemd/system/
sudo systemctl enable --now cache-me-outside.service
cmo host status | logs | backup | restore ARCHIVE | upgrade --image IMAGE:TAG | down | up
cmo host uninstall --yes [--purge]
```

`init` writes a Docker Compose project, an `.env`, a systemd unit and a
`secrets/` directory (0700, files 0600). It never overwrites existing secrets
or `.env`.

- The Compose network is pinned to an explicit subnet: `--subnet` or
  `CMO_SUBNET` (default `10.242.64.0/24`). Subnets that overlap
  `CMO_RESERVED_SUBNETS` (default `192.168.0.0/16 172.16.0.0/12`) are refused.
- cmod runs with a read-only root filesystem, `cap_drop: [ALL]`,
  `no-new-privileges`, a non-root user, a `tmpfs` for `/tmp` and a health check
  (`cmod healthcheck`). Secrets are mounted as files and passed as `*_FILE`
  variables, never as plain environment values.
- The port is published on `127.0.0.1` only; put your TLS reverse proxy in front.
- `backup` briefly stops cmod and archives `data/` (never `secrets/` or `.env`)
  into `backups/` with mode 0600. `restore` validates the archive, stages it and
  rolls back if the swap fails.
- `upgrade` switches the image, pulls and restarts with `--wait`; on any failure
  it puts the previous image back and restarts it.

## cmo-agent

`cmo-agent` runs next to the instances on a node. Each interval it:

1. fetches desired instance state from `GET /api/nodes/desired` (node token),
2. writes per-instance runtime config into `CMO_AGENT_STATE` (0600), including
   the Encryptoglyph encryption-at-rest settings (provider, key reference and
   `CMO_ENCRYPTOGLYPH_URL`; never key material),
3. applies memory, eviction policy and allowed settings with `CONFIG SET`, and
   starts or stops instances with the configured commands,
4. reads live health and metrics with `INFO` and posts them to
   `POST /api/nodes/report`,
5. sends `POST /api/nodes/heartbeat`.

`cmo instances metrics` and the web console show agent data while it is fresh
(under 5 minutes). Settings: `CMO_SERVER_URL`, `CMO_NODE_TOKEN` (or
`CMO_NODE_TOKEN_FILE`), `CMO_NODE_NAME`, `CMO_AGENT_TARGETS` (JSON file mapping
instance ids to addresses and password files), `CMO_AGENT_STATE`,
`CMO_AGENT_INTERVAL`.

## Self-update

Releases come from the GitGoat Releases API: `CMO_RELEASE_BASE_URL` (default
`https://gitgoat.io`) and `CMO_RELEASE_REPO`.

- `cmo self-update --check` reports whether a newer `vX.Y.Z` release exists (prereleases are ignored).
- `cmo self-update` applies it only when `SELF_UPDATE_ENABLED=true`. It
  downloads the platform asset and `SHA256SUMS` from the release host only,
  verifies the SHA-256 digest before changing anything, swaps the binary
  atomically (keeping `cmo.previous`), runs the new binary's version check and
  rolls back automatically if that fails.
- `integration/updater.py --apply` follows the same rules for the integration
  files: GitGoat by default, digest check, post-write verification with
  automatic restore, and the `SELF_UPDATE_ENABLED` gate.

## Desktop app (`desktop/`)

An Electron app for Linux (AppImage, deb), Windows (NSIS) and macOS (DMG).

- **Control Plane Mode** opens the cmod web console from a server profile URL
  (HTTPS required) in its own session partition. Several profiles can be kept.
  An optional API token is stored with the OS keychain via Electron
  `safeStorage` and attached only to that server's `/api/` requests.
- **Studio (Direct Instance Mode)** connects over TCP or TLS to any
  Redis-compatible server: connection manager, key browser (`SCAN` with a
  pattern filter, type, TTL and value inspector, string and hash editing, TTL
  changes), a confirm-first delete that needs the key name typed back and
  completes only when the server confirms, a RESP command console (destructive
  commands ask first), server info with live metrics, and a slowlog viewer.
  TLS is required for non-local servers unless plaintext is allowed explicitly.
- **Hardening:** `contextIsolation`, `sandbox` and no `nodeIntegration` on every
  window; a strict CSP (no inline script, no network access from the
  renderer); all network I/O happens in the main process; the preload bridge
  exposes a fixed list of IPC calls and the main process rejects calls from any
  other sender; navigation and new windows are blocked (https links open in the
  system browser); permission requests are denied.

```sh
cd desktop
ELECTRON_SKIP_BINARY_DOWNLOAD=1 npm ci   # CI; drop the variable to run the app locally
npm run check && npm test && npm run build
npm start          # run locally
npm run dist       # package with electron-builder
```
