#!/usr/bin/env bash
# Syntax and dry-run verification for AWS, Azure, and GCP VM image builders.
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
DUMMY_BASE="${WORK}/debian-12-genericcloud.qcow2"
printf 'dummy-qcow2' > "$DUMMY_BASE"

for s in build-aws-ami.sh build-azure-vhd.sh build-gcp-image.sh; do
  bash -n "${HERE}/${s}"
  "${HERE}/${s}" --help >/dev/null
done

"${HERE}/build-aws-ami.sh" --base "$DUMMY_BASE" --out "${WORK}/aws" --version v0.1.0-rc.7 --arch x86_64 --region us-west-2 --bucket cmo-staging --import --dry-run >/dev/null
test -f "${WORK}/aws/cmo-node-v0.1.0-rc.7-aws-x86_64.manifest.json"
grep -q '"imds_support": "v2.0"' "${WORK}/aws/cmo-node-v0.1.0-rc.7-aws-x86_64.manifest.json"

"${HERE}/build-azure-vhd.sh" --base "$DUMMY_BASE" --out "${WORK}/azure" --version v0.1.0-rc.7 --resource-group rg-cmo --storage-account sacmo --location westus2 --import --dry-run >/dev/null
test -f "${WORK}/azure/cmo-node-v0.1.0-rc.7-azure.manifest.json"
grep -q '"hyperv_generation": "V2"' "${WORK}/azure/cmo-node-v0.1.0-rc.7-azure.manifest.json"

"${HERE}/build-gcp-image.sh" --base "$DUMMY_BASE" --out "${WORK}/gcp" --version v0.1.0-rc.7 --project cmo-prod --bucket cmo-staging --import --dry-run >/dev/null
test -f "${WORK}/gcp/cmo-node-v0-1-0-rc-7-gcp.manifest.json"
grep -q '"GVNIC"' "${WORK}/gcp/cmo-node-v0-1-0-rc-7-gcp.manifest.json"

if "${HERE}/build-aws-ami.sh" --base "$DUMMY_BASE" --out "${WORK}/aws-bad" --import --dry-run 2>/dev/null; then
  echo "expected build-aws-ami.sh to reject --import without --region/--bucket" >&2
  exit 1
fi

echo "cloud image script checks passed."
