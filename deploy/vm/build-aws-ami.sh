#!/usr/bin/env bash
# Build and optionally import a Cache Me Outside AWS EBS-backed AMI from a
# Debian 12 cloud-init qcow2 produced by packaging/images/build-images.sh.
#
# Usage:
#   deploy/vm/build-aws-ami.sh --base BASE.qcow2 --out OUTDIR [options]
#
# Options:
#   --base PATH          Base Debian 12 cloud-init qcow2 image (required)
#   --out DIR            Output directory for raw image, manifest, SHA256SUMS (required)
#   --version VER        Version label (default: dev)
#   --arch ARCH          x86_64 or arm64 (default: x86_64)
#   --disk-size-gb N     Virtual disk size in GiB (default: 8)
#   --region REGION      AWS region for import (optional; required for --import)
#   --bucket BUCKET      S3 bucket for staging raw disk (optional; required for --import)
#   --import             Upload to S3, run ec2 import-snapshot, and register HVM AMI
#   --dry-run            Validate arguments and emit planned steps/manifest without modifying cloud resources
#   -h, --help           Show this help
set -euo pipefail

BASE=""
OUT=""
VERSION="dev"
ARCH="x86_64"
DISK_SIZE_GB="8"
REGION=""
BUCKET=""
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
    --arch) ARCH="${2:-}"; shift 2 ;;
    --disk-size-gb) DISK_SIZE_GB="${2:-}"; shift 2 ;;
    --region) REGION="${2:-}"; shift 2 ;;
    --bucket) BUCKET="${2:-}"; shift 2 ;;
    --import) DO_IMPORT=1; shift ;;
    --dry-run) DRY_RUN=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

[[ -n "$BASE" ]] || { echo "--base is required" >&2; exit 2; }
[[ -n "$OUT" ]] || { echo "--out is required" >&2; exit 2; }
[[ -f "$BASE" ]] || { echo "base image not found: $BASE" >&2; exit 1; }
case "$ARCH" in
  x86_64|arm64) ;;
  *) echo "--arch must be x86_64 or arm64, got: $ARCH" >&2; exit 2 ;;
esac
if [[ "$DO_IMPORT" -eq 1 && ( -z "$REGION" || -z "$BUCKET" ) ]]; then
  echo "--import requires --region and --bucket" >&2
  exit 2
fi

mkdir -p "$OUT"
NAME="cmo-node-${VERSION}-aws-${ARCH}"
RAW_IMG="${OUT}/${NAME}.raw"
MANIFEST="${OUT}/${NAME}.manifest.json"
S3_KEY="cmo-images/${NAME}.raw"

DRY_JSON="false"
if [[ "$DRY_RUN" -eq 1 ]]; then DRY_JSON="true"; fi

cat > "$MANIFEST" <<JSON
{
  "cloud": "aws",
  "name": "${NAME}",
  "version": "${VERSION}",
  "architecture": "${ARCH}",
  "disk_size_gb": ${DISK_SIZE_GB},
  "format": "raw",
  "imds_support": "v2.0",
  "ena_support": true,
  "encrypted_root": true,
  "cloud_init_template": "packaging/cloud-init/cmo-node.yaml",
  "dry_run": ${DRY_JSON}
}
JSON

if [[ "$DRY_RUN" -eq 1 ]]; then
  echo "[dry-run] qemu-img convert -f qcow2 -O raw ${BASE} ${RAW_IMG}"
  echo "[dry-run] qemu-img resize -f raw ${RAW_IMG} ${DISK_SIZE_GB}G"
  echo "[dry-run] sha256sum ${NAME}.raw > ${OUT}/SHA256SUMS"
  if [[ "$DO_IMPORT" -eq 1 ]]; then
    echo "[dry-run] aws --region ${REGION} s3 cp ${RAW_IMG} s3://${BUCKET}/${S3_KEY}"
    echo "[dry-run] aws --region ${REGION} ec2 import-snapshot --encrypted --disk-container Format=RAW,UserBucket={S3Bucket=${BUCKET},S3Key=${S3_KEY}}"
    echo "[dry-run] aws --region ${REGION} ec2 register-image --name ${NAME} --architecture ${ARCH} --virtualization-type hvm --ena-support --imds-support v2.0 --root-device-name /dev/xvda"
  fi
  echo "[dry-run] wrote ${MANIFEST}"
  exit 0
fi

command -v qemu-img >/dev/null || { echo "qemu-img is required" >&2; exit 1; }
qemu-img convert -f qcow2 -O raw "$BASE" "$RAW_IMG"
qemu-img resize -q -f raw "$RAW_IMG" "${DISK_SIZE_GB}G"
(cd "$OUT" && sha256sum "${NAME}.raw" > SHA256SUMS)
echo "Built AWS raw image: ${RAW_IMG}"

if [[ "$DO_IMPORT" -eq 1 ]]; then
  command -v aws >/dev/null || { echo "aws CLI is required for --import" >&2; exit 1; }
  aws --region "$REGION" s3 cp "$RAW_IMG" "s3://${BUCKET}/${S3_KEY}"
  TASK_ID="$(aws --region "$REGION" ec2 import-snapshot \
    --description "Cache Me Outside ${VERSION} (${ARCH})" \
    --encrypted \
    --disk-container "Format=RAW,UserBucket={S3Bucket=${BUCKET},S3Key=${S3_KEY}}" \
    --query 'ImportTaskId' --output text)"
  echo "Started snapshot import task: ${TASK_ID}"
  echo "Monitor with: aws --region ${REGION} ec2 describe-import-snapshot-tasks --import-task-ids ${TASK_ID}"
  echo "Once completed, register AMI with --ena-support --imds-support v2.0 --virtualization-type hvm."
fi
