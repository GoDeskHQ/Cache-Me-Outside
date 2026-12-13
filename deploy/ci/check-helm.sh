#!/usr/bin/env bash
# Helm lint, render and schema checks for every topology, plus the chart policy tests.
# Needs helm and kubeconform on PATH and python3 with PyYAML (CMO_PYTHON points at one).
set -euo pipefail
cd "$(dirname "$0")/../.."
chart=deploy/helm/cache-me-outside
k8s=1.31.0

helm lint "$chart" --strict
for topology in standalone sentinel cluster; do
    helm lint "$chart" --strict --set "topology=${topology}"
    helm template cmo "$chart" --set "topology=${topology}" \
        | kubeconform -strict -summary -kubernetes-version "$k8s"
done
helm template cmo "$chart" --set topology=cluster --set cluster.scaleJob.enabled=true \
    | kubeconform -strict -summary -kubernetes-version "$k8s"
helm template cmo "$chart" \
    --set metrics.exporter.enabled=true \
    --set metrics.serviceMonitor.enabled=true \
    --set metrics.grafanaDashboard.enabled=true \
    | kubeconform -strict -summary -kubernetes-version "$k8s" -skip ServiceMonitor

if helm template cmo "$chart" --set topology=standalone | grep -q 'hostPort:'; then
    echo "default chart rendered a hostPort" >&2
    exit 1
fi
if helm template cmo "$chart" --set topology=standalone \
    --set hostPort.enabled=true --set hostPort.address=0.0.0.0 >/dev/null 2>&1; then
    echo "chart accepted hostPort 0.0.0.0" >&2
    exit 1
fi
if helm template cmo "$chart" --set topology=cluster \
    --set cluster.announce.mode=ip >/dev/null 2>&1; then
    echo "chart accepted announce ip without hostPort" >&2
    exit 1
fi
if helm template cmo "$chart" | grep -Eq '^  name: (redis|valkey)$'; then
    echo "chart rendered a generic redis or valkey Service name" >&2
    exit 1
fi
if grep -Eq '^[[:space:]]+- (redis|valkey)$' deploy/docker-compose.proxy-net.yml; then
    echo "proxy-net still advertises a generic alias" >&2
    exit 1
fi

"${CMO_PYTHON:-python3}" deploy/ci/check-helm-policy.py
echo "helm checks ok"
