#!/bin/sh
# Used by the image HEALTHCHECK and the Kubernetes readiness probe. Reads the
# runtime environment so the Dockerfile does not have to escape passwords or
# the port. CMO_APP_USER_FILE and CMO_APP_PASSWORD_FILE are read when set.
set -eu

for n in APP_USER APP_PASSWORD; do
    eval "f=\"\${CMO_${n}_FILE:-}\""
    if [ -n "$f" ] && [ -r "$f" ]; then
        v="$(cat "$f")"
        export "CMO_${n}=${v}"
    fi
done

port="${CMO_PORT:-6379}"
valkey-cli -h 127.0.0.1 -p "$port" \
    --user "$CMO_APP_USER" \
    -a "$CMO_APP_PASSWORD" \
    --no-auth-warning \
    ping | grep -q PONG
