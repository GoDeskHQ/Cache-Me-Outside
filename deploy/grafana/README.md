# Prometheus & Grafana for Cache Me Outside

Ready-to-run Prometheus and Grafana provisioning with zero manual wiring.

## Quick start (Docker Compose)

1. Save your `cmod` node/metrics bearer token (the same value as `CMO_NODE_TOKEN` on `cmod`) to a mode-`0600` secret file:

```bash
mkdir -p deploy/grafana/secrets
printf '%s' "$CMO_NODE_TOKEN" > deploy/grafana/secrets/cmo_metrics_token
chmod 600 deploy/grafana/secrets/cmo_metrics_token
```

2. Start Prometheus and Grafana attached to your existing Cache Me Outside internal Docker network (`CMO_NETWORK`, default `cache-me-outside`):

```bash
cd deploy/grafana
docker compose -f monitoring-compose.yml up -d
```

3. Open Grafana locally at `http://127.0.0.1:3001` (or tunnel over SSH/WireGuard). The `CMO Prometheus` datasource and all three dashboards under the **Cache Me Outside** folder are provisioned automatically:
   - **Cache Me Outside: overview** (`cmo-overview.json`) — engine ops, hit ratio, memory, clients, evictions, replicas (from `tools/otlp` via Prometheus's OTLP receiver).
   - **Cache Me Outside: tenant** (`cmo-tenant.json`) — per-database view with a `$db` picker.
   - **Cache Me Outside: control plane & build cache** (`cmo-control-plane.json`) — `cmod` HTTP request rate/latency, reporting instances, goroutines, and RailYard shared build-cache entries, bytes, hit ratio, evictions, and active leases (scraped from `GET /api/admin/metrics`).

## Engine OTLP metrics

`monitoring-compose.yml` starts Prometheus with `--web.enable-otlp-receiver`. Point `tools/otlp` at `http://prometheus:9090/api/v1/otlp/v1/metrics` on the internal network to populate the overview and tenant dashboards.

## Security boundary

- `GET /api/admin/metrics` is always authenticated (requires `Authorization: Bearer <CMO_NODE_TOKEN>` or an admin session) and is never exposed unauthenticated on the public site.
- Both Prometheus (`127.0.0.1:9090`) and Grafana (`127.0.0.1:3001`) bind to loopback by default.

## Regenerating dashboards

After editing `tools/grafana/gen_dashboards.py`, regenerate the committed JSON files and run the test suite:

```bash
python3 tools/grafana/gen_dashboards.py
python3 -m unittest discover -s tools/grafana
```
