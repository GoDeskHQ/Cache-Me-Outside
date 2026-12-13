# Release hardening checks

## Host auto-update (R2)

`cmo host auto-update [--check] [--port 8080] [--health-attempts 30]` deploys
the newest stable GitGoat release on a host installed with `cmo host init`:

1. The release must carry `SHA256SUMS` and `cmod_linux_<arch>`, and the
   binary's SHA-256 must match its entry; otherwise nothing changes.
2. `CMO_IMAGE` in the host `.env` is moved to the release tag, pulled and
   started with the Compose health check (`up --wait`).
3. `/api/health` on the local port must answer 200, or the previous image is
   put back and started again.

It only deploys when `SELF_UPDATE_ENABLED=true` (environment or host
`.env`); `--check` reports what it would deploy. Release builds now include
`cmod_linux_amd64` and `cmod_linux_arm64` for this verification.

## Exposure check and compliance evidence (R3)

    python3 deploy/ci/exposure-check.py https://cache.example.com --out exposure-report.json

Checks security headers, `security.txt` (Contact and an unexpired Expires),
the policy pages, that metrics, debug, profiling, API docs, dotfiles and git
metadata are not exposed, and that the built shell loads its JS and CSS. The
JSON report is timestamped and maps every check to SOC 2 criteria; keep it
with the release as evidence. Exit status 1 means a check failed.

## Mirror cut-over (R4)

`deploy/ci/check-mirror-cutover.py` (CI Guards) fails on any reference to the
GitHub container registry, workflows that use actions outside the allow-list
or call GitHub's API, uploads or package registries, and release, updater or
deploy defaults that do not point at GitGoat.

## Dockerfile copy lists

`deploy/ci/check-go-copy-lists.py` (CI Guards) walks the Go imports of every
command a Dockerfile stage builds or tests and fails when a needed
`internal/` or `cmd/` folder is not copied into that stage (or is excluded by
an allow-list `.dockerignore`).
