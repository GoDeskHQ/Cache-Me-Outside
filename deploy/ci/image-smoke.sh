#!/usr/bin/env bash
# Build the runtime image and prove the Kubernetes-style hardening works with Docker alone:
# read-only root filesystem, a small tmpfs, no capabilities, uid 999, and every
# credential delivered as a mounted file (CMO_*_FILE), never as an environment value.
# Uses named volumes only, so it also works where the runner's Docker daemon cannot see the checkout.
set -euo pipefail
cd "$(dirname "$0")/../.."

image="cache-me-outside:ci"
name="cmo-ci-smoke"
auth_vol="cmo-ci-auth"
data_vol="cmo-ci-data"

cleanup() {
    docker rm -f "$name" >/dev/null 2>&1 || true
    docker volume rm -f "$auth_vol" "$data_vol" >/dev/null 2>&1 || true
}
trap cleanup EXIT
cleanup

rand() { head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n'; }
admin_pass="$(rand)"
app_pass="$(rand)"

# The runner's Docker disk is shared with the other CI jobs. Clear stale build
# cache and unused images first, and report free space so a full disk is obvious.
docker builder prune -f --filter until=2h >/dev/null 2>&1 || true
docker image prune -f --filter until=2h >/dev/null 2>&1 || true
docker system df 2>/dev/null || true

docker build -t "$image" .

docker volume create "$auth_vol" >/dev/null
docker volume create "$data_vol" >/dev/null
docker run --rm -v "$auth_vol:/auth" --entrypoint sh "$image" -c '
    umask 022
    printf "%s\n" cmo_admin > /auth/admin-user
    printf "%s\n" "$0" > /auth/admin-password
    printf "%s\n" cmo_app > /auth/app-user
    printf "%s\n" "$1" > /auth/app-password
' "$admin_pass" "$app_pass"

docker run -d --name "$name" \
    --read-only --tmpfs /tmp:rw,mode=1777,size=32m \
    --cap-drop ALL --security-opt no-new-privileges --user 999:999 \
    -v "$data_vol:/data" -v "$auth_vol:/etc/cmo-auth:ro" \
    -e CMO_ADMIN_USER_FILE=/etc/cmo-auth/admin-user \
    -e CMO_ADMIN_PASSWORD_FILE=/etc/cmo-auth/admin-password \
    -e CMO_APP_USER_FILE=/etc/cmo-auth/app-user \
    -e CMO_APP_PASSWORD_FILE=/etc/cmo-auth/app-password \
    "$image" >/dev/null

ready=0
for _ in $(seq 1 60); do
    if docker exec "$name" /usr/local/bin/healthcheck.sh >/dev/null 2>&1; then
        ready=1
        break
    fi
    sleep 1
done
if [ "$ready" -ne 1 ]; then
    echo "server never became ready; container log and Docker disk use:" >&2
    docker system df >&2 || true
    docker logs "$name" >&2 || true
    exit 1
fi
echo "ok   ready with a read-only root filesystem and file-based credentials"

docker exec "$name" valkey-cli -h 127.0.0.1 PING | grep -q NOAUTH
echo "ok   unauthenticated clients are refused"

docker exec "$name" sh -c 'valkey-cli -h 127.0.0.1 --user "$(cat "$CMO_ADMIN_USER_FILE")" -a "$(cat "$CMO_ADMIN_PASSWORD_FILE")" --no-auth-warning INFO server' \
    | grep -q 'cmo_version:.*-cmo'
echo "ok   admin login works and reports the CMO version"

docker exec "$name" sh -c 'valkey-cli -h 127.0.0.1 --user "$(cat "$CMO_APP_USER_FILE")" -a "$(cat "$CMO_APP_PASSWORD_FILE")" --no-auth-warning SET smoke 1' \
    | grep -q OK
echo "ok   app login works"

if docker inspect --format '{{json .Config.Env}}' "$name" | grep -Eq 'PASSWORD=[^"]'; then
    echo "a password is set as a plain environment value" >&2
    exit 1
fi
echo "ok   no password in the container environment"

if docker exec "$name" sh -c 'touch /usr/local/bin/should-fail' 2>/dev/null; then
    echo "root filesystem is writable" >&2
    exit 1
fi
echo "ok   root filesystem is read-only"
echo "image-smoke: ok"
