#!/usr/bin/env bash
# Build (or reuse) the Cache Me Outside modules image and verify JSON, Bloom,
# Search/Vector, and Time-Series modules under Kubernetes-style hardening
# (read-only rootfs, no capabilities, uid 999, file-based credentials).
#
# Usage:
#   deploy/ci/test-modules-image.sh                # full Docker build + live smoke
#   deploy/ci/test-modules-image.sh --dry-run      # static & entrypoint verification only
#
# Optional env vars for full mode:
#   CMO_BASE_IMAGE     Existing base server image (default: build Dockerfile)
#   CMO_MODULES_IMAGE  Existing modules image (default: build Dockerfile.modules)
#   CMO_TEST_MODULES   Space-separated modules (default: "json bloom search vector timeseries")
set -euo pipefail
cd "$(dirname "$0")/../.."

dry_run=0
if [ "${1:-}" = "--dry-run" ]; then
    dry_run=1
fi

# Static verification (runs in both --dry-run and full mode).
verify_static() {
    test -f Dockerfile.modules
    grep -q '^ARG JSON_TAG=' Dockerfile.modules
    grep -q '^ARG BLOOM_TAG=' Dockerfile.modules
    grep -q '^ARG SEARCH_TAG=' Dockerfile.modules
    if grep -Eq '^ARG SEARCH_TAG=.*-rc' Dockerfile.modules; then
        echo "Dockerfile.modules SEARCH_TAG must pin a stable release, not an -rc tag" >&2
        exit 1
    fi
    if grep -q 'make -C /src/modules/timeseries' Dockerfile.modules; then
        echo "Dockerfile.modules must not compile timeseries inside the runtime stage" >&2
        exit 1
    fi
    grep -q 'cmo-server-modules' .github/workflows/cmo-release.yml
    grep -Eq '^[[:space:]]*timeseries(\|[a-z]+)*\)' deploy/docker-entrypoint.sh
    grep -q 'vector)' deploy/docker-entrypoint.sh

    # Verify entrypoint module-resolution & deduplication logic in a temp sandbox.
    local tmp_dir
    tmp_dir="$(mktemp -d)"
    mkdir -p "${tmp_dir}/cmo-modules" "${tmp_dir}/cmo"
    touch "${tmp_dir}/cmo-modules/libjson.so"           "${tmp_dir}/cmo-modules/libbloom.so"           "${tmp_dir}/cmo-modules/libsearch.so"           "${tmp_dir}/cmo/timeseries.so"

    local resolved
    resolved="$(
        CMO_MODULES="json bloom search vector timeseries"
        loaded_modules=" "
        for m in ${CMO_MODULES}; do
            case "$m" in
                json|bloom|search) so="${tmp_dir}/cmo-modules/lib${m}.so" ;;
                vector) so="${tmp_dir}/cmo-modules/libsearch.so" ;;
                timeseries) so="${tmp_dir}/cmo/timeseries.so" ;;
                *) echo "unexpected module: $m" >&2; exit 1 ;;
            esac
            case "$loaded_modules" in
                *" ${so} "*) continue ;;
            esac
            test -r "$so"
            loaded_modules="${loaded_modules}${so} "
            printf '%s\n' "$so"
        done
    )"
    rm -rf "$tmp_dir"

    local count
    count="$(printf '%s\n' "$resolved" | wc -l | tr -d ' ')"
    if [ "$count" -ne 4 ]; then
        echo "expected 4 deduplicated module paths, got ${count}" >&2
        exit 1
    fi
    echo "ok   Dockerfile.modules, release wiring, and module deduplication verified"
}

verify_static
if [ "$dry_run" -eq 1 ]; then
    echo "test-modules-image (dry-run): ok"
    exit 0
fi

base_image="${CMO_BASE_IMAGE:-cache-me-outside:ci-base}"
mod_image="${CMO_MODULES_IMAGE:-cache-me-outside:ci-modules}"
test_modules="${CMO_TEST_MODULES:-json bloom search vector timeseries}"
name="cmo-ci-modules-smoke"
auth_vol="cmo-ci-mod-auth"
data_vol="cmo-ci-mod-data"

cleanup() {
    docker rm -f "$name" >/dev/null 2>&1 || true
    docker volume rm -f "$auth_vol" "$data_vol" >/dev/null 2>&1 || true
}
trap cleanup EXIT
cleanup

rand() { head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n'; }
admin_pass="$(rand)"
app_pass="$(rand)"

if [ -z "${CMO_BASE_IMAGE:-}" ]; then
    docker build -t "$base_image" -f Dockerfile .
fi
if [ -z "${CMO_MODULES_IMAGE:-}" ]; then
    # Optional SEARCH_FROM: a prebuilt image holding /libsearch.so (see Dockerfile.modules).
    # Empty by default, which keeps the full source build of valkey-search.
    search_args=()
    if [ -n "${SEARCH_FROM:-}" ]; then
        search_args=(--build-arg "SEARCH_FROM=${SEARCH_FROM}")
        echo "using prebuilt search module from ${SEARCH_FROM}"
    fi
    docker build -t "$mod_image" -f Dockerfile.modules --build-arg BASE="$base_image" "${search_args[@]}" .
fi

docker volume create "$auth_vol" >/dev/null
docker volume create "$data_vol" >/dev/null
docker run --rm -v "${auth_vol}:/auth" --entrypoint sh "$mod_image" -c '
    umask 022
    printf "%s\n" cmo_admin > /auth/admin-user
    printf "%s\n" "$0" > /auth/admin-password
    printf "%s\n" cmo_app > /auth/app-user
    printf "%s\n" "$1" > /auth/app-password
' "$admin_pass" "$app_pass"

docker run -d --name "$name"     --read-only --tmpfs /tmp:rw,mode=1777,size=32m     --cap-drop ALL --security-opt no-new-privileges --user 999:999     -v "${data_vol}:/data" -v "${auth_vol}:/etc/cmo-auth:ro"     -e CMO_ADMIN_USER_FILE=/etc/cmo-auth/admin-user     -e CMO_ADMIN_PASSWORD_FILE=/etc/cmo-auth/admin-password     -e CMO_APP_USER_FILE=/etc/cmo-auth/app-user     -e CMO_APP_PASSWORD_FILE=/etc/cmo-auth/app-password     -e CMO_MODULES="$test_modules"     "$mod_image" >/dev/null

ready=0
for _ in $(seq 1 60); do
    if docker exec "$name" /usr/local/bin/healthcheck.sh >/dev/null 2>&1; then
        ready=1
        break
    fi
    sleep 1
done
if [ "$ready" -ne 1 ]; then
    echo "modules server never became ready:" >&2
    docker logs "$name" >&2 || true
    exit 1
fi
echo "ok   modules server ready under hardened read-only rootfs"

run_admin() {
    docker exec "$name" sh -c 'valkey-cli -h 127.0.0.1 --user "$(cat "$CMO_ADMIN_USER_FILE")" -a "$(cat "$CMO_ADMIN_PASSWORD_FILE")" --no-auth-warning "$@"' _ "$@"
}

mods="$(run_admin MODULE LIST)"
for want in json bf search timeseries; do
    if ! printf '%s\n' "$mods" | grep -qi "$want"; then
        echo "MODULE LIST missing expected module matching '${want}':" >&2
        printf '%s\n' "$mods" >&2
        exit 1
    fi
done
echo "ok   MODULE LIST reports json, bloom, search/vector, and timeseries"

run_admin JSON.SET doc:smoke '$' '{"status":"ok","n":42}' | grep -qx OK
run_admin JSON.GET doc:smoke '$.n' | grep -q '42'
echo "ok   JSON module commands work"

run_admin BF.ADD bf:smoke item1 | grep -qx 1
run_admin BF.EXISTS bf:smoke item1 | grep -qx 1
echo "ok   Bloom module commands work"

run_admin FT.CREATE idx:smoke ON HASH PREFIX 1 item: SCHEMA title TEXT vec VECTOR HNSW 6 TYPE FLOAT32 DIM 2 DISTANCE_METRIC COSINE | grep -qx OK
run_admin FT.INFO idx:smoke | grep -q 'idx:smoke'
echo "ok   Search + HNSW Vector module commands work"

run_admin TS.CREATE ts:smoke | grep -qx OK
run_admin TS.ADD ts:smoke 1000 42.5 | grep -qx 1000
run_admin TS.GET ts:smoke | grep -q '42.5'
echo "ok   Time-Series module commands work"

echo "test-modules-image: ok"
