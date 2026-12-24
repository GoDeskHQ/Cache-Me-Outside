# Cache-Me-Outside

Cache-Me-Outside (CMO) is GoDesk's Redis-protocol-compatible caching platform. It is the cache we build and run for GoDesk services. The server, protocol, and command names are unchanged, so existing clients keep working.

`INFO server` includes `cmo_version`, the engine version plus `-cmo`. `valkey_version` stays numeric for client compatibility.

Portions of the code are derived from open-source software under the BSD 3-Clause License. See [COPYING](../../COPYING) and [NOTICE](../../NOTICE).

## Docs

- [Build](build.md)
- [Deploy](deploy.md)
- [Config](config.md)
- [Scaling](scaling.md)
- [Kubernetes](kubernetes.md)
- [Virtual machines](virtual-machines.md)
- [Deployment targets](targets.md)
- [Security defaults](security.md)
- [Benchmarking](benchmarking.md)
- [Upstream sync](upstream-sync.md)
- [Roadmap](roadmap.md)
- [Warm restart](warm-restart.md)
- [DRAM + flash hybrid storage](hybrid-storage.md)
- [TTL-grouped storage](ttl-segments.md)
- [Forkless snapshots](forkless-snapshots.md)
- [Active-active CRDT replication](crdt.md)
- [Path hash (PH* commands)](path-hash.md)
- [Plan catalogs, CLIs and management APIs: which is which](catalogs-and-clis.md)
- [Management API and site](management-api.md)
- [Adopting the cache from another GoDesk app](../../INTEGRATION.md)
- [DDR3 network-RAM tier](../research/ddr3-network-ram-tier.md) (parked possibility, not a shipping feature)

## What this fork changes

The engine changes are additive: they add files and configuration options, and inherited commands keep their behaviour. Cache Me Outside code lives in the engine (`src/cmo_*`, `src/crdt/`, `src/tier/`, `src/rdb_forkless.*` and the newer command files), the in-tree modules (`modules/`), the control plane and CLIs (`cmd/`, `internal/`), the web console (`web/`), the desktop app (`desktop/`), SDKs (`sdk/`), tools and services (`tools/`), deployment and packaging (`deploy/`, `packaging/`, `terraform/`, `integration/`), and the three workflows in `.github/workflows/`. `REUSE.toml` lists exactly which paths are Cache Me Outside code. The server reports `cmo_version`. When `cmo-warm-enabled` is on, a clean shutdown writes a checkpoint that the next process loads if RDB and AOF did not. When `cmo-hybrid-enabled` is on, large strings spill to a flash log. When `cmo-ttl-segments` is on, keys that expire in the same time bucket are deleted together. All three are off unless configured. Binaries stay `valkey-server`, `valkey-cli`, and `valkey-benchmark`. `make install` still creates the `redis-*` symlinks. Standalone, Sentinel, and cluster layouts are selected with `deploy/up.sh` and do not rename those binaries. A `.deb` and a Helm chart install the same binaries on a VM or a Kubernetes cluster.
