#!/usr/bin/env bash
# Off-volume RDB backups with count, age, size-cap, and disk-headroom retention.
#
# Streams an RDB snapshot out of the running container with
# `valkey-cli --rdb -` (admin user) into CMO_BACKUP_DIR, which must be outside
# the Docker volume tree, writes a .sha256 next to it, then prunes old files.
#
#   CMO_BACKUP_DIR=/mnt/backups/cmo ./backup.sh          take one + prune
#   CMO_BACKUP_DIR=... ./backup.sh --prune-only           prune only
#   CMO_BACKUP_DIR=... ./backup.sh --verify FILE          check checksum + magic
#
# Retention:
#   - CMO_BACKUP_KEEP          minimum newest backups to keep for age pruning (default 7)
#   - CMO_BACKUP_MAX_AGE_DAYS  drop backups beyond KEEP older than N days (default 30)
#   - CMO_BACKUP_MAX_BYTES     hard total size cap across all backups in bytes (default 0 = off)
#   - CMO_BACKUP_MIN_FREE      minimum free disk bytes required on CMO_BACKUP_DIR (default 0 = off)
# The newest valid backup is never deleted.
set -euo pipefail

cd "$(dirname "$0")"
# shellcheck source=lib.sh
source ./lib.sh

: "${CMO_BACKUP_KEEP:=7}"
: "${CMO_BACKUP_MAX_AGE_DAYS:=30}"
: "${CMO_BACKUP_MAX_BYTES:=0}"
: "${CMO_BACKUP_MIN_FREE:=0}"

die() { echo "backup: $*" >&2; exit 1; }

[[ "$CMO_BACKUP_KEEP" =~ ^[1-9][0-9]*$ ]] || die "CMO_BACKUP_KEEP must be a positive integer"
[[ "$CMO_BACKUP_MAX_AGE_DAYS" =~ ^[0-9]+$ ]] || die "CMO_BACKUP_MAX_AGE_DAYS must be an integer"
[[ "$CMO_BACKUP_MAX_BYTES" =~ ^[0-9]+$ ]] || die "CMO_BACKUP_MAX_BYTES must be a non-negative integer"
[[ "$CMO_BACKUP_MIN_FREE" =~ ^[0-9]+$ ]] || die "CMO_BACKUP_MIN_FREE must be a non-negative integer"
[[ -n "${CMO_BACKUP_DIR:-}" ]] || die "set CMO_BACKUP_DIR to a directory outside the data volume"
case "$CMO_BACKUP_DIR" in
    /*) ;;
    *) die "CMO_BACKUP_DIR must be an absolute path" ;;
esac
case "$CMO_BACKUP_DIR" in
    /var/lib/docker* | /var/lib/containerd*) die "CMO_BACKUP_DIR must be off the Docker volume tree" ;;
esac

free_bytes() {
    if [[ -n "${CMO_BACKUP_TEST_FREE_BYTES:-}" ]]; then
        echo "$CMO_BACKUP_TEST_FREE_BYTES"
        return 0
    fi
    df -PB1 --output=avail "$CMO_BACKUP_DIR" | tail -n 1 | tr -d '[:space:]'
}

cleanup_stale_partials() {
    local p
    while IFS= read -r p; do
        [[ -n "$p" ]] || continue
        rm -f -- "$p"
        echo "pruned stale partial $(basename "$p")"
    done < <(find "$CMO_BACKUP_DIR" -maxdepth 1 -type f -name 'cmo-*.rdb.partial' 2>/dev/null)
}

verify() {
    local file="$1"
    [[ -s "$file" ]] || die "missing or empty: ${file}"
    [[ -f "${file}.sha256" ]] || die "no checksum for ${file}"
    (cd "$(dirname "$file")" && sha256sum -c --status "$(basename "$file").sha256") \
        || die "checksum mismatch: ${file}"
    local magic
    magic="$(head -c 5 "$file")"
    [[ "$magic" == "REDIS" || "$magic" == "VALKE" ]] || die "not an RDB file: ${file}"
    echo "ok ${file}"
}

backup_total_bytes() {
    local total=0 f sz
    while IFS= read -r f; do
        [[ -n "$f" ]] || continue
        sz="$(stat -c %s "${CMO_BACKUP_DIR}/${f}" 2>/dev/null || echo 0)"
        total=$((total + sz))
    done < <(find "$CMO_BACKUP_DIR" -maxdepth 1 -type f -name 'cmo-*.rdb' -printf '%f\n' 2>/dev/null)
    echo "$total"
}

prune() {
    local files=() f i=0 now age_s
    now="$(date +%s)"
    age_s=$((CMO_BACKUP_MAX_AGE_DAYS * 86400))
    cleanup_stale_partials
    # Pass 1: age + count retention (names sort by UTC timestamp, newest first).
    mapfile -t files < <(find "$CMO_BACKUP_DIR" -maxdepth 1 -type f -name 'cmo-*.rdb' -printf '%f\n' | sort -r)
    for f in "${files[@]}"; do
        i=$((i + 1))
        if ((i <= CMO_BACKUP_KEEP)); then continue; fi
        local mtime
        mtime="$(stat -c %Y "${CMO_BACKUP_DIR}/${f}")"
        if ((now - mtime > age_s)); then
            rm -f -- "${CMO_BACKUP_DIR}/${f}" "${CMO_BACKUP_DIR}/${f}.sha256"
            echo "pruned ${f}"
        fi
    done

    # Pass 2: hard total size cap (drop oldest first, never delete newest valid backup).
    if ((CMO_BACKUP_MAX_BYTES > 0)); then
        mapfile -t files < <(find "$CMO_BACKUP_DIR" -maxdepth 1 -type f -name 'cmo-*.rdb' -printf '%f\n' | sort)
        local remaining="${#files[@]}" total
        total="$(backup_total_bytes)"
        for f in "${files[@]}"; do
            ((total <= CMO_BACKUP_MAX_BYTES)) && break
            ((remaining <= 1)) && break
            local sz
            sz="$(stat -c %s "${CMO_BACKUP_DIR}/${f}" 2>/dev/null || echo 0)"
            rm -f -- "${CMO_BACKUP_DIR}/${f}" "${CMO_BACKUP_DIR}/${f}.sha256"
            total=$((total - sz))
            remaining=$((remaining - 1))
            echo "pruned ${f} (size-cap)"
        done
    fi

    # Pass 3: disk headroom enforcement (drop oldest first while below MIN_FREE, keep newest).
    if ((CMO_BACKUP_MIN_FREE > 0)); then
        mapfile -t files < <(find "$CMO_BACKUP_DIR" -maxdepth 1 -type f -name 'cmo-*.rdb' -printf '%f\n' | sort)
        local remaining="${#files[@]}" avail
        avail="$(free_bytes)"
        for f in "${files[@]}"; do
            ((avail >= CMO_BACKUP_MIN_FREE)) && break
            ((remaining <= 1)) && break
            local sz
            sz="$(stat -c %s "${CMO_BACKUP_DIR}/${f}" 2>/dev/null || echo 0)"
            rm -f -- "${CMO_BACKUP_DIR}/${f}" "${CMO_BACKUP_DIR}/${f}.sha256"
            avail=$((avail + sz))
            remaining=$((remaining - 1))
            echo "pruned ${f} (headroom)"
        done
    fi
}

mode="${1:-backup}"
case "$mode" in
    --verify) [[ $# -eq 2 ]] || die "usage: --verify FILE"; verify "$2"; exit 0 ;;
    --prune-only) mkdir -p "$CMO_BACKUP_DIR"; prune; exit 0 ;;
    backup) ;;
    *) die "unknown argument: ${mode}" ;;
esac

umask 077
mkdir -p "$CMO_BACKUP_DIR"
cleanup_stale_partials

# Pre-flight disk headroom guard: prune old backups if low, refuse if still below MIN_FREE.
if ((CMO_BACKUP_MIN_FREE > 0)); then
    avail="$(free_bytes)"
    if ((avail < CMO_BACKUP_MIN_FREE)); then
        prune
        avail="$(free_bytes)"
        if ((avail < CMO_BACKUP_MIN_FREE)); then
            die "insufficient free disk space (${avail} bytes < CMO_BACKUP_MIN_FREE=${CMO_BACKUP_MIN_FREE})"
        fi
    fi
fi

cmo_load_env
container="$(cmo_standalone_name)"
stamp="$(date -u +%Y%m%dT%H%M%SZ)"
out="${CMO_BACKUP_DIR}/cmo-${container}-${stamp}.rdb"
tmp="${out}.partial"
trap 'rm -f -- "$tmp"' EXIT

cmo_admin "$container" --rdb - >"$tmp" 2>/dev/null || die "RDB transfer failed"
[[ -s "$tmp" ]] || die "RDB transfer was empty"
mv -- "$tmp" "$out"
(cd "$CMO_BACKUP_DIR" && sha256sum "$(basename "$out")" >"$(basename "$out").sha256")
verify "$out"
prune
