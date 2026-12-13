# Releases, images and the production stack

## Release workflow (`.github/workflows/cmo-release.yml`)

Runs on GitGoat Actions only. A push of a tag like `v1.4.0` (or a manual run
with a version) does the following, in order:

1. **Verification gate (`verify`):** workflow allowlist, branding guard,
   compose pin check, REUSE, Python helper tests, then `go vet` and
   `go test -race` for cmod, cmo and cmo-agent, the web build with the
   built-shell check, the live smoke of cmod serving the app, and the desktop
   check, tests and build. Publishing (`publish`) has `needs: verify` and never
   runs if any of these fail.
2. **Private images** are pushed to the GitGoat container registry under
   `<registry>/<owner>/cache-me-outside/`: `cmo-server` (the engine),
   `cmod` (API and web console) and `cmo-agent`. Each is tagged with the
   version and `sha-<12 chars>`; stable versions also move `latest`. The pushed
   digests are written to `images.txt`.
3. **Binaries:** `cmo` for Linux (amd64, arm64), macOS (amd64, arm64) and
   Windows (amd64), and `cmo-agent` for Linux (amd64, arm64), named
   `cmo_<os>_<arch>[.exe]`, plus `cache-me-outside-integration.tar.gz`.
4. **`SHA256SUMS`** covers every asset.
5. **GitGoat Release** `v<version>` is created (or reused on a re-run) by
   `deploy/ci/publish-release.py`. Versions with a suffix (`-rc.1`) are
   prereleases, which the updaters ignore.

`cmo self-update` and `integration/updater.py` read this release, check
`SHA256SUMS` before applying, and roll back if the new version fails
verification.

**Token:** add a repository secret `CMO_RELEASE_TOKEN` (a GitGoat token with
package write and release write). Without it the workflow falls back to the job
token, which may not be allowed to push packages. The token is only passed to
`docker login --password-stdin` and the release API header.

## Production stack

See [deploy/prod/README.md](../../deploy/prod/README.md): cmod, cmo-server and
cmo-agent behind Traefik HTTPS, a pinned internal subnet, file-mounted secrets,
read-only containers and real health checks.
