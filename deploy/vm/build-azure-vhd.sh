#!/usr/bin/env bash
# Build and optionally import a Cache Me Outside Azure fixed-size VHD (1 MiB
# aligned) from a Debian 12 cloud-init qcow2 image.
#
# Usage:
#   deploy/vm/build-azure-vhd.sh --base BASE.qcow2 --out OUTDIR [options]
#
# Options:
#   --base PATH                Base Debian 12 cloud-init qcow2 image (required)
#   --out DIR                  Output directory for fixed VHD, manifest, SHA256SUMS (required)
#   --version VER              Version label (default: dev)
#   --disk-size-gb N           Virtual disk size in GiB, aligned to 1 MiB (default: 8)
#   --resource-group RG        Azure resource group (required for --import)
#   --storage-account SA       Azure storage account (required for --import)
#   --container NAME           Blob container for page blob upload (default: cmo-images)
#   --location LOC             Azure region (required for --import)
#   --import                   Upload page blob and create Azure Gen2 Managed Image
#   --dry-run                  Validate arguments and emit planned steps/manifest without modifying cloud resources
#   -h, --help                 Show this help
set -euo pipefail

BASE=""
OUT=""
VERSION="dev"
DISK_SIZE_GB="8"
RESOURCE_GROUP=""
STORAGE_ACCOUNT=""
CONTAINER="cmo-images"
LOCATION=""
DO_IMPORT=0
DRY_RUN=0

usage() {
  sed -n '2,19p' "$0" | sed 's/^# \{0,1\}//'
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --base) BASE="${2:-}"; shift 2 ;;
    --out) OUT="${2:-}"; shift 2 ;;
    --version) VERSION="${2:-}"; shift 2 ;;
    --disk-size-gb) DISK_SIZE_GB="${2:-}"; shift 2 ;;
    --resource-group) RESOURCE_GROUP="${2:-}"; shift 2 ;;
    --storage-account) STORAGE_ACCOUNT="${2:-}"; shift 2 ;;
    --container) CONTAINER="${2:-}"; shift 2 ;;
    --location) LOCATION="${2:-}"; shift 2 ;;
    --import) DO_IMPORT=1; shift ;;
    --dry-run) DRY_RUN=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

[[ -n "$BASE" ]] || { echo "--base is required" >&2; exit 2; }
[[ -n "$OUT" ]] || { echo "--out is required" >&2; exit 2; }
[[ -f "$BASE" ]] || { echo "base image not found: $BASE" >&2; exit 1; }
if [[ "$DO_IMPORT" -eq 1 && ( -z "$RESOURCE_GROUP" || -z "$STORAGE_ACCOUNT" || -z "$LOCATION" ) ]]; then
  echo "--import requires --resource-group, --storage-account, and --location" >&2
  exit 2
fi

mkdir -p "$OUT"
NAME="cmo-node-${VERSION}-azure"
VHD_IMG="${OUT}/${NAME}.vhd"
MANIFEST="${OUT}/${NAME}.manifest.json"
ALIGNED_BYTES=$(( DISK_SIZE_GB * 1024 * 1024 * 1024 ))

DRY_JSON="false"
if [[ "$DRY_RUN" -eq 1 ]]; then DRY_JSON="true"; fi

cat > "$MANIFEST" <<JSON
{
  "cloud": "azure",
  "name": "${NAME}",
  "version": "${VERSION}",
  "disk_size_gb": ${DISK_SIZE_GB},
  "aligned_bytes": ${ALIGNED_BYTES},
  "format": "vpc-fixed-vhd",
  "hyperv_generation": "V2",
  "cloud_init_template": "packaging/cloud-init/cmo-node.yaml",
  "dry_run": ${DRY_JSON}
}
JSON

if [[ "$DRY_RUN" -eq 1 ]]; then
  echo "[dry-run] qemu-img convert -f qcow2 -O raw ${BASE} <tmp.raw>"
  echo "[dry-run] qemu-img resize -f raw <tmp.raw> ${ALIGNED_BYTES}"
  echo "[dry-run] qemu-img convert -f raw -O vpc -o subformat=fixed,force_size <tmp.raw> ${VHD_IMG}"
  echo "[dry-run] sha256sum ${NAME}.vhd > ${OUT}/SHA256SUMS"
  if [[ "$DO_IMPORT" -eq 1 ]]; then
    echo "[dry-run] az storage blob upload --account-name ${STORAGE_ACCOUNT} --container-name ${CONTAINER} --type page --file ${VHD_IMG} --name ${NAME}.vhd"
    echo "[dry-run] az image create --resource-group ${RESOURCE_GROUP} --name ${NAME} --location ${LOCATION} --os-type Linux --hyper-v-generation V2 --source https://${STORAGE_ACCOUNT}.blob.core.windows.net/${CONTAINER}/${NAME}.vhd"
  fi
  echo "[dry-run] wrote ${MANIFEST}"
  exit 0
fi

command -v qemu-img >/dev/null || { echo "qemu-img is required" >&2; exit 1; }
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
qemu-img convert -f qcow2 -O raw "$BASE" "$WORK/disk.raw"
qemu-img resize -q -f raw "$WORK/disk.raw" "$ALIGNED_BYTES"
qemu-img convert -f raw -O vpc -o subformat=fixed,force_size "$WORK/disk.raw" "$VHD_IMG"
(cd "$OUT" && sha256sum "${NAME}.vhd" > SHA256SUMS)
echo "Built Azure fixed VHD: ${VHD_IMG}"

if [[ "$DO_IMPORT" -eq 1 ]]; then
  command -v az >/dev/null || { echo "az CLI is required for --import" >&2; exit 1; }
  az storage blob upload \
    --account-name "$STORAGE_ACCOUNT" \
    --container-name "$CONTAINER" \
    --type page \
    --file "$VHD_IMG" \
    --name "${NAME}.vhd"
  az image create \
    --resource-group "$RESOURCE_GROUP" \
    --name "$NAME" \
    --location "$LOCATION" \
    --os-type Linux \
    --hyper-v-generation V2 \
    --source "https://${STORAGE_ACCOUNT}.blob.core.windows.net/${CONTAINER}/${NAME}.vhd"
fi
