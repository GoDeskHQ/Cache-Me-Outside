# Prometheus & Grafana Graphical Monitoring

Cache Me Outside supports full graphical monitoring with Prometheus and Grafana alongside the built-in web dashboard and headless `cmo` CLI.

## Architecture

1. **Control-plane & build-cache metrics (`cmod`):** Exposed in Prometheus text format (`0.0.4`) at `GET /api/admin/metrics`. Authentication is always required — either a bearer `CMO_NODE_TOKEN` (recommended for Prometheus scrapers) or an authenticated admin session. It is never exposed unauthenticated publicly.
2. **Cache-engine metrics (`cmo-server`):** Pushed via `tools/otlp` to Prometheus's native OTLP receiver (`--web.enable-otlp-receiver`), covering ops/sec, hit ratio, memory used vs. max, fragmentation, clients, rejected connections, evictions, expirations, commands, and replicas.

## Zero-Manual-Wiring Setup

All provisioning files live under `deploy/grafana/`:

- `deploy/grafana/prometheus.yml` — authenticated scrape config for `cmod:8080/api/admin/metrics` using `credentials_file: /etc/prometheus/secrets/cmo_metrics_token`.
- `deploy/grafana/monitoring-compose.yml` — optional Prometheus + Grafana stack bound to `127.0.0.1` by default.
- `deploy/grafana/provisioning/datasources/cmo.yaml` — provisions the `CMO Prometheus` datasource (`uid: cmo-prom`).
- `deploy/grafana/provisioning/dashboards/cmo.yaml` — loads all dashboards from `/var/lib/grafana/dashboards/cmo`.
- `deploy/grafana/dashboards/`:
  - `cmo-overview.json` — engine-wide overview
  - `cmo-tenant.json` — per-database tenant dashboard (`$db` variable)
  - `cmo-control-plane.json` — `cmod` HTTP requests, latency, instances reporting, goroutines, and RailYard build-cache metrics

### Launch Steps

```bash
mkdir -p deploy/grafana/secrets
printf '%s' "$CMO_NODE_TOKEN" > deploy/grafana/secrets/cmo_metrics_token
chmod 600 deploy/grafana/secrets/cmo_metrics_token

cd deploy/grafana
CMO_GRAFANA_ADMIN_PASSWORD="strong-local-password" \
  docker compose -f monitoring-compose.yml up -d
```

Then open Grafana at `http://127.0.0.1:3001` (or via an SSH/WireGuard tunnel).

## Security Rules

- Never place `/api/admin/metrics` behind a public unauthenticated reverse-proxy route.
- Keep `deploy/grafana/secrets/cmo_metrics_token` out of version control and mode `0600`.
- Keep Prometheus (`9090`) and Grafana (`3001`) bound to loopback or an internal admin network.

## Verifying Dashboard Generation

```bash
python3 tools/grafana/gen_dashboards.py
python3 -m unittest discover -s tools/grafana
```
