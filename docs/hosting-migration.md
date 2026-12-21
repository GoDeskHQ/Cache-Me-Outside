# Hosting migration plan: moving the production stack to better servers

Status: plan only. Nothing in this document changes the current deployment.
The production stack (the web console and API in `cmod`, the cache engine
`cmo-server` and the node agent `cmo-agent`) runs today on the current home
host, published through the house reverse proxy and a public edge that
terminates HTTPS. This plan describes why, when and how to move it to a
server built for a public cache service.

## 1. Why move

- **Single point of failure.** One home machine runs the stack. A hardware
  fault, a power cut, a system update or a local network change takes the
  whole service down, and there is no second machine to take over.
- **Residential uplink.** A home connection has limited and asymmetric
  bandwidth, no uptime guarantee, no provider-side DDoS mitigation and no
  datacenter redundancy for power and networking.
- **No public instance TCP.** The edge in front of the home host forwards
  only HTTP traffic. Redis-protocol clients that connect to an instance over
  TLS on port 6379 cannot reach it through that path, and the engine is
  bound to loopback on the home host, so instances are not reachable from
  outside today.
- **Shared resources.** The home host also runs other sites and tooling, so
  memory, disk and CPU are shared and another workload can starve the cache.

## 2. Target options

Prices are deliberately left out; collect current quotes when a move is
triggered. What matters for a Redis-alternative service:

- **RAM**: the cache lives in memory; size it for the data plus headroom for
  forks during saves and for growth.
- **NVMe storage**: snapshots and append-only persistence, and backups.
- **Network**: throughput, a generous or unmetered transfer allowance, and
  low latency to customers.
- **DDoS protection**: provider-side mitigation for public web and TCP ports.
- **Regions**: where customers are, for latency and data-residency needs.
- **Isolation and operations**: dedicated resources, snapshots, backups,
  monitoring and a support path.

| Option | Strengths | Trade-offs |
| --- | --- | --- |
| The VPS provider already used for other GoDesk services | Already set up, familiar tooling, quick to provision | Shared CPU and network; limited RAM per plan; noisy-neighbour risk |
| Dedicated or bare-metal server (for example Hetzner or OVH) | Dedicated CPU, large RAM, local NVMe, strong network, usually provider DDoS protection | Longer provisioning; hardware replacement depends on the provider; one server unless a second is added |
| Cloud VM (AWS, Azure or GCP) | Many regions, managed load balancers, snapshots, easy scaling, managed DDoS tiers | Highest cost per GB of RAM; egress charges; more moving parts |

**Recommended path.** Move to a dedicated or bare-metal server in the region
where customers are, with provider DDoS protection, enough RAM for the
planned cache size and local NVMe. Use the existing VPS provider only as a
short bridge if a move is forced before dedicated hardware is ready. Consider
a cloud VM when customers need several regions or managed failover. Plan a
second server (standby or replica) once an uptime commitment exists.

## 3. When to move (trigger criteria)

Start the move when any of these is true:

1. **First paying customers**, or a signed commitment that needs uptime.
2. **Public instance access is needed**: a customer wants to connect to an
   instance over the Redis protocol with TLS on port 6379.
3. **An uptime SLA is offered or requested** that a single home host cannot
   meet.
4. **Host resource limits**: memory pressure, disk space, CPU contention or
   bandwidth limits on the home host, or repeated incidents caused by it.
5. **A home-host incident** (outage, hardware fault, connectivity loss)
   affects the service.
6. **Compliance or customer requirements** for datacenter hosting, a region
   or provider certifications.

## 4. Migration runbook

Preparation, days before the switch:

1. **Choose and provision the target** (section 2). Harden it: SSH keys
   only, a firewall allowing 80 and 443 (and 6379 only once instance TCP is
   enabled), automatic security updates and time sync.
2. **Install Docker and Traefik on the target.** The target runs its own
   Traefik. Two TLS setups are possible:
   - **Direct TLS (preferred on a server with its own public address):**
     Traefik's HTTPS entrypoint serves the stack and Traefik obtains the
     certificates. Use the base `deploy/prod/docker-compose.yml` without the
     edge override, and set the Traefik network, entrypoint and certificate
     resolver in `.env`.
   - **Behind the public edge:** keep the same compose bundle and the edge
     override (`docker-compose.yml` plus `docker-compose.edge.yml`), with
     routers on the plain HTTP entrypoint, exactly as on the home host.
3. **Pin networks.** Every Compose network gets an explicit subnet outside
   `192.168.0.0/16` and outside the host's Docker default pool. The bundle
   uses `10.242.64.0/24` for the app network and `10.242.65.0/24` for the
   updater network; change them if the target already uses those ranges.
   Check with `python3 deploy/ci/check-compose-networks.py`.
4. **Copy the deployment folder**: the compose files, `.env` and the
   `secrets/` files, over an encrypted channel, never committed. Set
   `HOST_DEPLOY_DIR` to the folder on the target.
5. **Self-updater from GitGoat.** Enable the `self-update` profile with
   `SELF_UPDATE_ENABLED=true`, put the read-only GitGoat token in
   `secrets/gitgoat_token`, and set `CMO_COMPOSE_FILES` to the files in use.
   The updater follows GitGoat Releases, verifies each update and rolls back
   on failure. Confirm it reports being up to date on the current release.
6. **Start the stack on the target with an empty database** and check that
   every container is healthy.

Switch:

7. **Lower the DNS TTL** of the apex and `www` records (for example to 60
   seconds) at least one old TTL before the switch.
8. **Announce a short maintenance window** and stop writes on the home host:
   stop `cmod` and the agent so the database does not change during the copy.
9. **Back up cmod data** with the same method the updater uses:
   `docker cp <cmod container>:/data - > cmod-data.tar`. Record the running
   release and image digests, and keep a copy of the backup off both hosts.
10. **Restore on the target**: stop `cmod` there, run
    `docker cp - <cmod container>:/ < cmod-data.tar`, start the stack, and
    check `/api/health` and a sign-in on the target (for example with a
    hosts-file override before DNS changes).
11. **Switch traffic.**
    - Direct TLS: change the apex and `www` A records (and AAAA, if used) to
      the target's address.
    - Behind the public edge: point the edge routes for the apex and
      `www` at the target instead of the home host, or change the DNS records
      if the target is addressed directly.
12. **Verify** from outside: HTTPS on the apex and `www`; the `www`
    redirect; certificate validity; `/api/health`; sign-in with an emailed
    code; the user and admin dashboards; the 404 page; then the checklist in
    section 6.

After the switch:

13. **Keep the home host as a warm rollback for N days** (suggested
    N = 14). Leave its stack stopped but intact, with the pre-switch backup.
    To roll back, switch DNS or the edge routes back, and decide how to
    handle data written on the target after the switch: copy it back with the
    same method, or accept losing it if the window was short.
14. **Decommission the home host** after N days without issues: remove its
    stack and deployment folder, revoke tokens used only there, and remove
    its edge route. Ask before deleting anything.
15. **Restore the DNS TTL** to its normal value.

## 5. Instance TCP on the new host

Public Redis-protocol access needs a TCP path, which the HTTP-only edge
cannot provide. On a target with its own public address:

1. Add a Traefik TCP entrypoint for port 6379.
2. Route by TLS SNI with TCP routers, passing TLS through so the engine
   terminates it:
   - one hostname per instance, for example `{name}.cache.<domain>`, with a
     router rule matching that SNI and `tls.passthrough=true`, sending to
     that instance's engine;
   - or, if all instances share one engine endpoint, a single router that
     matches any SNI and sends to that endpoint.
   Use a wildcard certificate (or per-instance certificates) on the engine,
   and add the DNS records for the instance hostnames.
3. Keep the engine off every other public port; only Traefik publishes 6379.
4. Set `CMO_INSTANCE_HOST` so the console shows correct connection strings.
   It may contain `{name}` or `{id}`, for example
   `{name}.cache.<domain>`. When it is blank, the console uses the public
   site host. Set `CMO_INSTANCE_PORT=6379` and `CMO_INSTANCE_TLS=true`.
5. Test with a TLS Redis client against the instance host on port 6379 with
   an instance user, and confirm plain non-TLS connections are refused.
6. The current production compose keeps the engine on loopback only.
   Exposing it through Traefik TCP needs a small compose change (join the
   proxy network and add the TCP labels). Make that change in a pull request
   and test it on the target before enabling it.

## 6. Checklist

- [ ] Target provisioned and hardened; firewall set; Docker and Traefik running.
- [ ] Compose networks pinned outside `192.168.0.0/16` and the Docker pool.
- [ ] Self-updater enabled and following GitGoat Releases; verified.
- [ ] cmod data backed up and copied off both hosts before the switch.
- [ ] Data restored on the target; health, sign-in and dashboards checked
      there before DNS changes.
- [ ] DNS TTL lowered before the switch and restored afterwards.
- [ ] **Exposure check** run against the apex and `www` after the switch:
      public paths, page shell, security headers, security.txt, policy pages
      and auto-update from GitGoat.
- [ ] **Unslop review not affected**: hosting does not change the UI. If any
      page differs from the home host after the switch, run the Unslop review
      at desktop and mobile widths in light and dark.
- [ ] **Monitoring**: uptime checks on `/` and `/api/health`, certificate
      expiry, disk, memory, container health and the self-updater log, with
      alerts to the admin.
- [ ] **Proton Pass entries via Sam**: update the hosting, Traefik and server
      access entries for the new host; keep the existing login and release
      token entries; mark the old host as rollback until it is decommissioned.
- [ ] Home host kept as warm rollback for N days, then decommissioned with
      approval.

## 7. Migration Drill Checklist (Lab Rehearsal & Cutover Verification)

Exercise this checklist end-to-end in a staging or lab host before scheduling a production move. Record timestamps and operator sign-off for each phase.

### Phase A — Preflight & Target Provisioning
- [ ] Target host hardened: firewall restricts public ingress to TCP 80/443 (and 6379 only if SNI TLS passthrough is explicitly approved); SSH key-only.
- [ ] Docker Compose networks pass `python3 deploy/ci/check-compose-networks.py` (pinned subnets outside `192.168.0.0/16` and `172.16.0.0/12`).
- [ ] Target runs the exact release tag/digest matching production, with self-updater pointed at GitGoat Releases and verified in dry-run.
- [ ] Disk headroom verified on target data volume (>= 2x dataset + persistence disk-guard minimum free space).

### Phase B — Snapshot, Backup & Off-Host Copy Verification
- [ ] Run `deploy/backup.sh` and archive `cmod` SQLite state + engine persistence snapshot.
- [ ] Compute `sha256sum` on every backup archive and copy archives off both source and target hosts.
- [ ] Restore the archive onto the target host and verify row counts, user sign-in, and instance key counts match the source before touching DNS.

### Phase C — DNS / Portkyl TTL Lowering & Cutover Rehearsal
- [ ] Lower DNS TTL (e.g., to 60–300 s) at least 24 hours ahead and confirm propagation with `dig`.
- [ ] Verify the target via local `/etc/hosts` override (HTTPS apex, `www` redirect, `/api/health`, sign-in, user/admin dashboards).
- [ ] Execute final delta sync during the maintenance window, then switch DNS A/AAAA or Portkyl edge route to the target.

### Phase D — Post-Cutover Smoke, Exposure & Monitoring Verification
- [ ] Run `python3 deploy/ci/exposure-check.py https://cachemeoutside.co` — confirm 0 failures (security headers, HSTS, `security.txt`, policy pages, no exposed docs/metrics, real 404).
- [ ] Verify TLS certificate chain, expiry, and `www` -> apex 301 redirect.
- [ ] Verify Prometheus scrape / Grafana dashboards show target host CPU, memory, disk headroom, and healthy instance metrics.
- [ ] Verify self-updater container logs show clean check against GitGoat Releases with zero errors.

### Phase E — Rollback Verification Drill
- [ ] Rehearse switching DNS / Portkyl route back to the warm standby host in lab and measure time-to-recover (target: < 5 minutes).
- [ ] Document the data-delta policy for writes made during the cutover window (reverse sync via `cmo migrate --replace` or explicit acceptance).
- [ ] Confirm source host stays stopped (not deleted) as warm rollback for N days (default 14), then restore normal DNS TTL after stability sign-off.
