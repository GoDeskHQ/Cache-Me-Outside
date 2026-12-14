# Hypervisors and clouds

`cmo-agent platform` prints what the agent detected as JSON. The agent also sends it to cmod with every heartbeat.

| Platform | Detected from | Paravirtual NIC | Clock source | Guest agent (`cmo-guest-tools install`) |
|---|---|---|---|---|
| Proxmox VE | DMI QEMU (or a Proxmox SMBIOS string), `container=lxc` for containers | virtio_net | kvm-clock | qemu-guest-agent |
| KVM/QEMU, libvirt | DMI QEMU / Standard PC / KVM | virtio_net | kvm-clock | qemu-guest-agent |
| Nutanix AHV | DMI Nutanix / AHV | virtio_net | kvm-clock | qemu-guest-agent (Nutanix Guest Tools optional) |
| VMware vSphere/ESXi | DMI VMware, Inc. | vmxnet3 | tsc | open-vm-tools |
| Microsoft Hyper-V, Azure Stack HCI | DMI Microsoft Corporation / Virtual Machine | hv_netvsc | hyperv_clocksource_tsc_page | hyperv-daemons |
| Microsoft Azure | Hyper-V plus the Azure chassis asset tag | hv_netvsc, mlx5, mana | hyperv_clocksource_tsc_page | waagent |
| XCP-ng, Citrix Hypervisor (Xen) | DMI Xen / HVM domU, `/sys/hypervisor/type` | vif/xen-netfront | tsc or xen | xe-guest-utilities |
| AWS (Nitro) | DMI Amazon EC2 | ena | tsc (kvm-clock accepted) | none needed (SSM agent optional) |
| Google Cloud | DMI Google Compute Engine | gve or virtio_net | kvm-clock | google-guest-agent |

## Tuning advice

The agent logs advice at start, and `/app/monitoring` shows it:

- **Clock source.** If the hypervisor's preferred clock source is available but not in use, the advice gives the command to switch.
- **Ballooning.** When a balloon driver is loaded (`virtio_balloon`, `vmw_balloon`, `hv_balloon`, Xen), reserve the VM's memory.
- **NIC.** Flags an emulated NIC such as e1000 where a paravirtual one exists.
- **Disks.** Flags SSD-backed virtual disks that report themselves as rotational.
- **NUMA.** Notes when more than one NUMA node is visible.
- **Guest agent.** Notes when the matching guest agent is missing.

Memory hotplug is reported (`memory_hotplug`). The cache's `maxmemory` is fixed at start, so restart after adding memory.

## Time sync

Install chrony; `packaging/cloud-init/cmo-node.yaml` does this. Keep only one time source:

- On VMware, either let open-vm-tools sync the time or use chrony, not both.
- On Hyper-V and Azure, chrony reads the PTP clock (`/dev/ptp_hyperv`).

## Live migration (vMotion, Hyper-V Live Migration, XenMotion, AHV, Proxmox)

The stun guard is described in [Proxmox VE](proxmox.md#ha-and-live-migration) and works the same on every hypervisor:

- A stun longer than 3 seconds marks the node `settling`.
- cmod holds unreachable alarms for 90 seconds.
- Set `CMO_SENTINEL_DOWN_AFTER_MS` above the platform's worst stun.

Keep primaries and replicas apart with anti-affinity on each platform:

- vSphere: DRS VM-VM anti-affinity rules
- Hyper-V: AntiAffinityClassNames on the cluster group
- XCP-ng/Xen Orchestra: anti-affinity load-balancer rules
- Nutanix: VM-VM anti-affinity policy
- AWS: a spread placement group
- Azure: an availability set or availability zones
- GCP: a spread placement policy

## Images

Disk images come from the Debian 12 genericcloud image. Convert it with `qemu-img`:

| Target | Format | Command |
|---|---|---|
| Proxmox VE, KVM/libvirt, Nutanix AHV, XCP-ng | qcow2 | as built |
| Hyper-V / Azure Stack HCI | VHDX | `qemu-img convert -O vhdx` |
| VMware (inside an OVA) | streamOptimized VMDK | `qemu-img convert -O vmdk -o subformat=streamOptimized` |

Build all three from a Debian 12 genericcloud qcow2 with `packaging/images/build-images.sh BASE.qcow2 OUTDIR VERSION`. It writes `cmo-node-<version>.qcow2`, `.vhdx` and `.ova` plus `SHA256SUMS`. The OVA holds an OVF 1.0 descriptor (2 vCPU, 4 GB, paravirtual SCSI, vmxnet3, BIOS, host time sync off), the streamOptimized VMDK and a SHA256 manifest, in OVF order.

Cloud-init configures the node on first boot (`packaging/cloud-init/cmo-node.yaml`). On VMware, paste that file base64-encoded into the OVA's **cloud-init user-data** vApp property when you deploy it; cloud-init's OVF datasource reads it. Building the AWS, Azure and GCP machine images is still on the roadmap.

`packaging/images/smoke-boot.sh IMAGE AGENT EXPECT` boots any of the three under QEMU (KVM when available, otherwise software emulation), with SMBIOS strings that make the guest see VMware or Hyper-V hardware, and checks the hypervisor that `cmo-agent platform` reports. CI runs it for every format in the **VM images boot smoke** job.

## Monitoring integrations

Each user can connect their own hypervisor manager under **Monitoring > Hypervisor integrations** in the app. Cache Me Outside reads hosts and guests, keeps only the guests that run Cache Me Outside (tagged `cmo`, or named like one of your nodes), and raises warnings for a migrating guest, an HA error or fence, a stopped guest, an offline host, and two or more running nodes on one host (anti-affinity).

| Manager | URL | Credential | Read access needed |
|---|---|---|---|
| Proxmox VE | `https://<host>:8006` | API token: `user@realm!tokenid` plus its secret | `PVEAuditor` on `/` |
| VMware vCenter | `https://<vcenter>` | user and password (REST session) | Read-only role |
| Nutanix Prism Central | `https://<prism>:9440` | user and password (v3 API) | Viewer |
| Xen Orchestra | `https://<xo>` | authentication token | Read-only user |

- Credentials are encrypted at rest with the server's memory key (`CMO_MEMORY_KEY`); the API never returns them. Without a memory key the server refuses to store integrations.
- Integrations use HTTPS. Plain HTTP is refused unless the operator sets `CMO_HYPERVISOR_ALLOW_HTTP=true`.
- To stop the server being used to probe internal networks, private and loopback addresses are refused unless the operator sets `CMO_HYPERVISOR_ALLOW_PRIVATE=true`. Self-hosted managers on a private network need it.
- Self-signed certificates are accepted per integration only when the user unticks **Verify the TLS certificate**.
- Operators see every integration, its owner and its last status under **Admin > Platform > Hypervisor integrations** (no credentials).

## What was verified

| Check | How |
|---|---|
| Detection for all nine platforms, NIC and clock advice, balloon and guest-agent checks | unit tests with fixture sysfs trees (`internal/platform`) |
| Stun guard | unit test with a fake clock |
| qcow2 boot | the Debian 12 cloud image booted under QEMU (software emulation, no KVM) with cloud-init; `cmo-agent platform` reported `kvm`, virtio_net, and qemu-guest-agent missing |
| VHDX boot | the same image converted to VHDX booted with Hyper-V SMBIOS strings; reported `hyperv`, recommended hv_netvsc over the emulated virtio NIC, and flagged hyperv-daemons as missing |
| VMDK inside the OVA | `build-images.sh` built the OVA; `smoke-boot.sh` checked its manifest and booted the VMDK through a qcow2 overlay with VMware SMBIOS strings; reported `vmware` and flagged open-vm-tools as missing |
| Hypervisor integrations (Proxmox, vCenter, Prism, Xen Orchestra) | unit tests against mock HTTPS APIs shaped like each product's documented responses, plus API tests for credential sealing, per-user isolation and the admin view; not run against a real manager |
| OVA import into vSphere | not tested; the descriptor follows OVF 1.0 and VMware's schema |
| Real VMware, Hyper-V, Nutanix, XCP-ng and cloud hosts | not tested; detection there relies on documented DMI strings |
