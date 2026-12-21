#!/usr/bin/env bash
# Offline test for backup.sh: a stub `docker` streams a fake RDB, so no
# container or real data is touched.
set -euo pipefail
cd "$(dirname "$0")"
work="$(mktemp -d)"
trap 'rm -rf -- "$work"' EXIT
mkdir -p "$work/bin" "$work/out"
cat >"$work/bin/docker" <<'STUB'
#!/usr/bin/env bash
printf 'REDIS0011fake-rdb-body'
STUB
chmod +x "$work/bin/docker"
printf 'CMO_ADMIN_USER=admin\nCMO_ADMIN_PASSWORD=test-only-password-123\n' >"$work/env"
export PATH="$work/bin:$PATH" CMO_ENV_FILE="$work/env" CMO_BACKUP_DIR="$work/out"
fail() { echo "FAIL: $*" >&2; exit 1; }

# Ten old backups, 40 days old.
for n in 01 02 03 04 05 06 07 08 09 10; do
    f="$work/out/cmo-cache-me-outside-202601${n}T000000Z.rdb"
    printf 'REDIS0011old' >"$f"
    (cd "$work/out" && sha256sum "$(basename "$f")" >"$(basename "$f").sha256")
    touch -d '40 days ago' "$f"
done

# Stale .partial temp file should be cleaned up automatically.
printf 'partial-junk' >"$work/out/cmo-cache-me-outside-20260101T000000Z.rdb.partial"

CMO_BACKUP_KEEP=3 ./backup.sh >/dev/null
count="$(find "$work/out" -name 'cmo-*.rdb' | wc -l)"
[[ "$count" -eq 3 ]] || fail "expected 3 backups after prune, got ${count}"
[[ ! -f "$work/out/cmo-cache-me-outside-20260101T000000Z.rdb.partial" ]] || fail "stale partial file was not pruned"
newest="$(find "$work/out" -name 'cmo-*.rdb' | sort -r | head -1)"
./backup.sh --verify "$newest" >/dev/null || fail "fresh backup did not verify"

# Young files are kept even past KEEP.
for n in 11 12; do touch "$work/out/cmo-cache-me-outside-202601${n}T000000Z.rdb"; done
CMO_BACKUP_KEEP=1 ./backup.sh --prune-only >/dev/null
[[ -f "$work/out/cmo-cache-me-outside-20260111T000000Z.rdb" ]] || fail "young backup was pruned"

# Size-cap pruning: drops oldest backups first, always keeps the newest valid backup.
rm -rf "$work/out"/*
for n in 01 02 03 04; do
    f="$work/out/cmo-cache-me-outside-202602${n}T000000Z.rdb"
    printf 'REDIS0011%040d' "$n" >"$f"
    (cd "$work/out" && sha256sum "$(basename "$f")" >"$(basename "$f").sha256")
done
# Each file is 49 bytes; cap at 100 bytes keeps 2 newest (03 and 04).
CMO_BACKUP_KEEP=10 CMO_BACKUP_MAX_BYTES=100 ./backup.sh --prune-only >/dev/null
count="$(find "$work/out" -name 'cmo-*.rdb' | wc -l)"
[[ "$count" -eq 2 ]] || fail "expected 2 backups after size-cap prune, got ${count}"
[[ -f "$work/out/cmo-cache-me-outside-20260204T000000Z.rdb" ]] || fail "newest backup deleted by size-cap"
# Even with tiny cap (1 byte), newest backup is NEVER deleted.
CMO_BACKUP_KEEP=10 CMO_BACKUP_MAX_BYTES=1 ./backup.sh --prune-only >/dev/null
count="$(find "$work/out" -name 'cmo-*.rdb' | wc -l)"
[[ "$count" -eq 1 ]] || fail "expected 1 newest backup preserved under tiny cap, got ${count}"
[[ -f "$work/out/cmo-cache-me-outside-20260204T000000Z.rdb" ]] || fail "newest backup was deleted under tiny cap"

# Disk-headroom guard: refuses new backup when free space remains below CMO_BACKUP_MIN_FREE.
if CMO_BACKUP_MIN_FREE=1000000 CMO_BACKUP_TEST_FREE_BYTES=100 ./backup.sh 2>/dev/null; then
    fail "backup succeeded despite insufficient free disk space"
fi

# Tampering is caught.
printf 'x' >>"$work/out/cmo-cache-me-outside-20260204T000000Z.rdb"
if ./backup.sh --verify "$work/out/cmo-cache-me-outside-20260204T000000Z.rdb" 2>/dev/null; then fail "tampered backup verified"; fi

# Refusals.
if CMO_BACKUP_DIR=/var/lib/docker/volumes/x ./backup.sh 2>/dev/null; then fail "accepted docker volume path"; fi
if CMO_BACKUP_DIR=rel ./backup.sh 2>/dev/null; then fail "accepted relative path"; fi
if CMO_BACKUP_KEEP=0 ./backup.sh 2>/dev/null; then fail "accepted KEEP=0"; fi
if CMO_BACKUP_MAX_BYTES=-5 ./backup.sh 2>/dev/null; then fail "accepted negative MAX_BYTES"; fi
if CMO_BACKUP_MIN_FREE=abc ./backup.sh 2>/dev/null; then fail "accepted non-integer MIN_FREE"; fi
echo "backup-test: ok"
