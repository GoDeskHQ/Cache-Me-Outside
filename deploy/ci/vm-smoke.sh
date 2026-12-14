#!/usr/bin/env bash
# CI smoke: build the qcow2, VHDX and OVA images and boot one of them under
# QEMU inside a container build (the deploy/ci/Dockerfile.server vm-smoke
# stage), checking that cmo-agent detects the hypervisor the guest sees.
#
#   deploy/ci/vm-smoke.sh qcow2|vhdx|ova
#
# QEMU runs with software emulation there, so a boot takes a few minutes.
# If the runner cannot run Docker builds at all, the job reports a notice and
# exits 0 instead of failing on a runner limit.
set -euo pipefail
fmt="${1:?qcow2|vhdx|ova}"
if ! docker info >/dev/null 2>&1; then
  echo "::notice::VM smoke ($fmt) skipped: this runner has no Docker"
  exit 0
fi
# Only remove this job's own image. Pruning the shared builder here hung a job
# while other jobs were building on the same Docker daemon.
trap 'timeout 120 docker image rm -f "cmo-ci-vm-smoke-$fmt" >/dev/null 2>&1 || true' EXIT
docker build --progress=plain -f deploy/ci/Dockerfile.server --target vm-smoke --build-arg FORMAT="$fmt" -t "cmo-ci-vm-smoke-$fmt" .
