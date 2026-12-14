# Proxmox VE

Cache Me Outside runs on Proxmox VE in an LXC container, privileged or unprivileged, or in a KVM VM. `cmo-agent` detects which one it is in. It sizes memory from the container's cgroup, not the host, and it reports the host to cmod so alarms can wait out a live migration.

This page uses no real names or addresses. Replace the placeholders with your own.

## Pick LXC or a VM

| | LXC container | KVM VM |
|---|---|---|
| Overhead | lowest | small (virtio) |
| Memory | the cgroup limit (`--memory`) | the VM's RAM; ballooning is turned off |
| Live migration | restart migration only (`pct migrate --restart`) | online (`qm migrate --online`) |
| HA | `ha-manager add ct:<id>` | `ha-manager add vm:<id>` |
| Kernel tuning | the host's kernel | the guest's own |

Use an unprivileged container unless something needs host uid 0. CMO needs no extra capabilities in either kind.

## Install in an LXC container

On a Proxmox VE node, as root, put the release files (binaries plus `SHA256SUMS`) in a directory, then run:

```bash
packaging/proxmox/cmo-proxmox-lxc.sh --vmid 210 --from-dir ./cmo-release \
  --memory 2048 --cores 2 --storage local-lvm --bridge vmbr0 --vlan 30 \
  --ip 203.0.113.21/24 --gw 203.0.113.1 --data-mp local-lvm:16 --agent --onboot --ha
```

- The script creates the container from the newest `debian-12-standard` template and tags it `cmo`.
- It copies in the binaries and installs them with `packaging/install/cmo-install.sh`, which checks each file against `SHA256SUMS` first.
- `--privileged` makes a privileged container.
- `--data-mp` adds a separate volume at `/var/lib`. That keeps `/var/lib/cmod`, `/var/lib/cmo-agent` and the cache data on Proxmox storage that is backed up and survives rebuilds of the root filesystem.

Inside the container, set `CMO_SERVER_URL` and the node token in `/etc/cmo-agent/environment`. Then run `systemctl enable --now cmo-agent`. For the control plane use `--cmod` and `/etc/cmod/environment`.

### Memory inside LXC

Without lxcfs, `/proc/meminfo` in a container shows the whole host. `cmo-agent platform` reads the cgroup v2 `memory.max` of its own cgroup, then the container root, and falls back to cgroup v1. It reports:

- `memory.effective_bytes`: the smaller of the cgroup limit and MemTotal. CMO sizes caches from this value.
- `memory.source`: `cgroup` or `meminfo`.
- `memory.lxcfs`: true when `/proc/meminfo` is served by lxcfs. Proxmox ships lxcfs.

If lxcfs is missing and the limit is lower than MemTotal, the agent logs a warning and `/app/monitoring` shows the same advice. CPU quotas (`cpu.max`) are applied the same way.

## Install in a VM (cloud-init)

```bash
packaging/proxmox/cmo-proxmox-vm.sh --vmid 310 --image cmo-node.qcow2 \
  --storage local-lvm --snippets local --bridge vmbr0 --vlan 30 --ip dhcp --ha
```

The VM is created with these settings:

- q35 machine with OVMF firmware
- `virtio-scsi-single` disk with an IO thread, `discard=on` and `ssd=1`
- virtio NIC
- `cpu=host` and `numa=1`
- `balloon=0`, so the hypervisor cannot reclaim cache memory
- the QEMU guest agent enabled

The cloud-init user-data comes from `packaging/cloud-init/cmo-node.yaml` by default. It installs the guest agent that matches the hypervisor (`cmo-guest-tools install`), turns on chrony, applies the cache sysctls and starts `cmo-agent`.

## Networking

- Bridged on `vmbr0` (or any bridge). `--vlan` sets an 802.1Q tag on the container or VM port.
- Give each node one address other nodes can route to and set it as `CMO_BIND_ADDRESS` and `CMO_ANNOUNCE_IP`. Never bind `0.0.0.0`.
- Any subnet CMO or its compose files pin must sit outside `192.168.0.0/16`. A pinned network that overlaps the LAN takes the host off the network.

## Monitoring

`cmo-agent` sends its host report with every heartbeat. The report covers:

- hypervisor and container
- privileged or unprivileged
- usable memory, its source and lxcfs
- vCPUs, clock source and balloon driver
- guest agent
- tuning advice

Where it shows up:

- **/app/monitoring → Hosts and hypervisors** shows this for the hosts behind your instances.
- **/admin → Ops** shows it for every node.

To see node, VM and container health and the HA state next to your instances, add a Proxmox API token under **Monitoring > Hypervisor integrations**. Create it under Datacenter > Permissions > API Tokens with privilege separation on and the `PVEAuditor` role on `/`; nothing more is needed. Cache Me Outside reads `/cluster/resources` and `/cluster/ha/status/current`, matches guests tagged `cmo` (or named like your nodes) and warns on migrations, HA errors and nodes sharing a host. See [Hypervisors](hypervisors.md#monitoring-integrations) for the server settings.

## HA and live migration

- **Stun guard.** `cmo-agent` ticks every second. A gap of more than 3 seconds is a stun: the final copy of a live migration, a pause or a snapshot. The agent logs it and reports `settling`.
- **Held alarms.** For 90 seconds after a stun, cmod shows the node's instances as `migrating` with an info alert, not a critical "unreachable" alert.
- **Sentinel timing.** Set `CMO_SENTINEL_DOWN_AFTER_MS` above your longest expected stun. 10000 ms is a safe start for online migration. Otherwise Sentinel can fail over during a stun the primary recovers from.
- **Anti-affinity.** Keep a primary and its replicas on different Proxmox nodes, for example with HA groups or resource affinity rules. If one physical node fails, its HA restart then never takes both copies.
- **HA restart policy.** `--max_relocate 1 --max_restart 2` (set by the scripts) restarts the guest in place first, then moves it once.
- **LXC migration** is a restart. Its replicas resync from the primary, so migrate replicas first and the primary last, after a manual failover.

## What was verified

| Check | How |
|---|---|
| Privileged LXC | a Debian 12 container under LXC 6.0, with and without lxcfs; `cmo-agent platform` reported `lxc`, privileged, and `lxcfs` false then true |
| Unprivileged LXC | the same container with uid/gid mapped to 100000; reported `lxc`, unprivileged |
| systemd unit in unprivileged LXC | `cmo-install.sh` installed it and `systemctl enable --now cmo-agent` started it with the hardening in `cmo-agent.service` |
| cgroup v2 memory limits | covered by unit tests with fixture trees (the test machine could not delegate the memory controller) |
| Proxmox `pct` and `qm` scripts | syntax and shellcheck only; no Proxmox VE node was available, because nested KVM was not available |
