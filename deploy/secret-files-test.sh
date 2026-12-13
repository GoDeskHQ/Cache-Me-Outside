#!/usr/bin/env bash
# CMO_<NAME>_FILE support: the entrypoint loader and the health check read
# credentials from mounted files and never need them in the environment.
set -euo pipefail
cd "$(dirname "$0")"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

# Secret files end in a newline, as kubectl and most tools write them.
printf 'admin-name\n' > "$work/admin-user"
printf 'adminpassword-0123456789\n' > "$work/admin-password"
printf 'app-name\n' > "$work/app-user"
printf 'apppassword-0123456789\n' > "$work/app-password"

# Pull the loader out of the entrypoint so the test runs the shipped code.
sed -n '/^cmo_load_secret_files() {/,/^}/p' docker-entrypoint.sh > "$work/loader.sh"
[ -s "$work/loader.sh" ] || fail "loader not found in docker-entrypoint.sh"

run_loader() {
    env -i PATH="$PATH" "$@" sh -c '. "$1"; cmo_load_secret_files; printf "%s|%s|%s|%s|%s\n" "${CMO_ADMIN_USER:-}" "${CMO_ADMIN_PASSWORD:-}" "${CMO_APP_USER:-}" "${CMO_APP_PASSWORD:-}" "${CMO_REPL_USER:-}"' sh "$work/loader.sh"
}

got="$(run_loader CMO_ADMIN_USER_FILE="$work/admin-user" CMO_ADMIN_PASSWORD_FILE="$work/admin-password" \
    CMO_APP_USER_FILE="$work/app-user" CMO_APP_PASSWORD_FILE="$work/app-password" \
    CMO_REPL_USER_FILE="$work/not-there")"
[ "$got" = "admin-name|adminpassword-0123456789|app-name|apppassword-0123456789|" ] || fail "loader result: $got"
echo "ok   files are loaded, trailing newline stripped, a missing optional file is skipped"

got="$(run_loader CMO_ADMIN_USER=plain CMO_ADMIN_PASSWORD_FILE="$work/admin-password")"
[ "$got" = "plain|adminpassword-0123456789|||" ] || fail "env fallback result: $got"
echo "ok   plain environment values still work next to files"

# The health check reads the app credentials from files.
mkdir "$work/bin"
cat > "$work/bin/valkey-cli" <<'STUB'
#!/bin/sh
user=""; pass=""
while [ $# -gt 0 ]; do
    case "$1" in --user) user="$2"; shift ;; -a) pass="$2"; shift ;; esac
    shift
done
[ "$user" = app-name ] && [ "$pass" = apppassword-0123456789 ] && echo PONG
STUB
chmod +x "$work/bin/valkey-cli"
env -i PATH="$work/bin:$PATH" CMO_APP_USER_FILE="$work/app-user" CMO_APP_PASSWORD_FILE="$work/app-password" sh ./healthcheck.sh \
    || fail "healthcheck.sh did not authenticate from files"
echo "ok   healthcheck.sh authenticates from files"
if env -i PATH="$work/bin:$PATH" CMO_APP_USER_FILE="$work/app-user" CMO_APP_PASSWORD_FILE="$work/missing" sh ./healthcheck.sh 2>/dev/null; then
    fail "healthcheck.sh passed without credentials"
fi
echo "ok   healthcheck.sh fails when credentials are missing"
echo "secret-files-test: ok"
