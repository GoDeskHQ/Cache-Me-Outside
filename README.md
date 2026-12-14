# Cache Me Outside

Cache Me Outside (CMO) is a high-performance, Redis-protocol-compatible caching platform from GoDesk: an in-memory data store with a management API, command-line tooling, Docker and Kubernetes deployment, and a web console. Existing clients that speak the RESP wire protocol keep working without changes.

> Status: the engine and the deploy tooling are working and tested. The production web app, user accounts, desktop app, and release pipeline are being built; see [docs/PLAN-2026-12.md](docs/PLAN-2026-12.md).

## What is in this repository

| Path | What it is |
|---|---|
| `src/`, `modules/` | The server engine (C) and loadable modules, including the time-series module |
| `deploy/` | Docker Compose files, operator scripts (backup, restore, scale, failover, allow-list), Helm chart, Grafana dashboards |
| `packaging/` | Debian package, systemd units, cloud-init, Ansible |
| `tools/` | Management API, `cmoctl`, proxy, MCP server, routing and tiering libraries |
| `site/` | Public site and console (demo-capable) |
| `sdk/` | Python, Node, and Go client helpers |
| `terraform/` | Terraform provider |
| `docs/cache-me-outside/` | Operator documentation |

## Quick start (Docker)

```sh
cd deploy
cp cache-me-outside.env.example .env   # set both passwords, then chmod 600 .env
./up.sh                                # standalone node, published on 127.0.0.1:6379
./smoke.sh --no-up                     # health and read/write check
```

Sentinel and cluster topologies: `./up.sh sentinel` and `./up.sh cluster`. Every Docker network this tooling creates is pinned to an explicit subnet (see `CMO_SUBNET` in [docs/cache-me-outside/config.md](docs/cache-me-outside/config.md)).

## Build from source

```sh
make -j"$(nproc)"          # add BUILD_TLS=yes for TLS
./runtest --single unit/cmo-version
```

The server binary and command-line tools keep their historical `valkey-*` file names so existing scripts and packages continue to work; `make install` also adds `redis-*` compatibility links.

## Kubernetes

```sh
helm lint deploy/helm/cache-me-outside
helm template cmo deploy/helm/cache-me-outside
```

See [docs/cache-me-outside/kubernetes.md](docs/cache-me-outside/kubernetes.md) for secure defaults, node tuning, and image digest pinning.

## Documentation

- Operator docs: [docs/cache-me-outside/](docs/cache-me-outside/README.md)
- Production deploy: [deploy/prod/README.md](deploy/prod/README.md); plan to move to better servers later: [docs/hosting-migration.md](docs/hosting-migration.md)
- Roadmap and build plan: [docs/PLAN-2026-12.md](docs/PLAN-2026-12.md)
- Security policy: [SECURITY.md](SECURITY.md)
- Contributing: [CONTRIBUTING.md](CONTRIBUTING.md)

## License

Copyright (c) 2026 GoDesk. Portions of this software are derived from open-source code released under the BSD 3-Clause License. The license text and every required copyright notice are preserved in [COPYING](COPYING) and [NOTICE](NOTICE), and in the headers of the source files. Cache Me Outside is not affiliated with or endorsed by the authors of that code.
