#!/usr/bin/env bash
# Build and optionally import a Cache Me Outside GCP Compute Engine image
# (disk.raw packed in oldgnu tar.gz) from a Debian 12 cloud-init qcow2 image.
#
# Usage:
#   deploy/vm/build-gcp-image.sh --base BASE.qcow2 --out OUTDIR [options]
#
# Options:
#   --base PATH          Base Debian 12 cloud-init qcow2 image (required)
#   --out DIR            Output directory for tar.gz, manifest, SHA256SUMS (required)
#   --version VER        Version label (default: dev)
#   --disk-size-gb N     Virtual disk size in GiB, 1 GiB aligned (default: 8)
#   --project ID         GCP project ID (required for --import)
#   --bucket BUCKET      GCS bucket for staging tar.gz (required for --import)
#   --family NAME        GCP image family (default: cmo-node)
#   --import             Upload to GCS and run gcloud compute images create
#   --dry-run            Validate arguments and emit planned steps/manifest without modifying cloud resources
#   -h, --help           Show this help
set -euo pipefail

BASE=""
OUT=""
VERSION="dev"
DISK_SIZE_GB="8"
PROJECT=""
BUCKET=""
FAMILY="cmo-node"
DO_IMPORT=0
DRY_RUN=0

usage() {
  sed -n '2,18p' "$0" | sed 's/^# \{0,1\}//'
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --base) BASE="${2:-}"; shift 2 ;;
    --out) OUT="${2:-}"; shift 2 ;;
    --version) VERSION="${2:-}"; shift 2 ;;
    --disk-size-gb) DISK_SIZE_GB="${2:-}"; shift 2 ;;
    --project) PROJECT="${2:-}"; shift 2 ;;
    --bucket) BUCKET="${2:-}"; shift 2 ;;
    --family) FAMILY="${2:-}"; shift 2 ;;
    --import) DO_IMPORT=1; shift ;;
    --dry-run) DRY_RUN=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

[[ -n "$BASE" ]] || { echo "--base is required" >&2; exit 2; }
[[ -n "$OUT" ]] || { echo "--out is required" >&2; exit 2; }
[[ -f "$BASE" ]] || { echo "base image not found: $BASE" >&2; exit 1; }
if [[ "$DO_IMPORT" -eq 1 && ( -z "$PROJECT" || -z "$BUCKET" ) ]]; then
  echo "--import requires --project and --bucket" >&2
  exit 2
fi

mkdir -p "$OUT"
SAFE_VER="$(printf '%s' "$VERSION" | tr '[:upper:]._' '[:lower:]--' | tr -cd 'a-z0-9-')"
NAME="cmo-node-${SAFE_VER}-gcp"
ARCHIVE="${OUT}/${NAME}.tar.gz"
MANIFEST="${OUT}/${NAME}.manifest.json"
GCS_URI="gs://${BUCKET}/cmo-images/${NAME}.tar.gz"

DRY_JSON="false"
if [[ "$DRY_RUN" -eq 1 ]]; then DRY_JSON="true"; fi

cat > "$MANIFEST" <<JSON
{
  "cloud": "gcp",
  "name": "${NAME}",
  "version": "${VERSION}",
  "family": "${FAMILY}",
  "disk_size_gb": ${DISK_SIZE_GB},
  "format": "oldgnu-tar-gz-disk-raw",
  "guest_os_features": ["VIRTIO_SCSI_MULTIQUEUE", "GVNIC", "UEFI_COMPATIBLE"],
  "cloud_init_template": "packaging/cloud-init/cmo-node.yaml",
  "dry_run": ${DRY_JSON}
}
JSON

if [[ "$DRY_RUN" -eq 1 ]]; then
  echo "[dry-run] qemu-img convert -f qcow2 -O raw ${BASE} <work>/disk.raw"
  echo "[dry-run] qemu-img resize -f raw <work>/disk.raw ${DISK_SIZE_GB}G"
  echo "[dry-run] tar -C <work> --format=oldgnu -Sczf ${ARCHIVE} disk.raw"
  echo "[dry-run] sha256sum ${NAME}.tar.gz > ${OUT}/SHA256SUMS"
  if [[ "$DO_IMPORT" -eq 1 ]]; then
    echo "[dry-run] gcloud storage cp ${ARCHIVE} ${GCS_URI}"
    echo "[dry-run] gcloud compute images create ${NAME} --project=${PROJECT} --family=${FAMILY} --source-uri=${GCS_URI} --guest-os-features=VIRTIO_SCSI_MULTIQUEUE,GVNIC,UEFI_COMPATIBLE"
  fi
  echo "[dry-run] wrote ${MANIFEST}"
  exit 0
fi

command -v qemu-img >/dev/null || { echo "qemu-img is required" >&2; exit 1; }
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
qemu-img convert -f qcow2 -O raw "$BASE" "$WORK/disk.raw"
qemu-img resize -q -f raw "$WORK/disk.raw" "${DISK_SIZE_GB}G"
tar -C "$WORK" --format=oldgnu -Sczf "$ARCHIVE" disk.raw
(cd "$OUT" && sha256sum "${NAME}.tar.gz" > SHA256SUMS)
echo "Built GCP Compute Engine image archive: ${ARCHIVE}"

if [[ "$DO_IMPORT" -eq 1 ]]; then
  command -v gcloud >/dev/null || { echo "gcloud CLI is required for --import" >&2; exit 1; }
  gcloud storage cp "$ARCHIVE" "$GCS_URI"
  gcloud compute images create "$NAME" \
    --project="$PROJECT" \
    --family="$FAMILY" \
    --source-uri="$GCS_URI" \
    --guest-os-features=VIRTIO_SCSI_MULTIQUEUE,GVNIC,UEFI_COMPATIBLE
fi
