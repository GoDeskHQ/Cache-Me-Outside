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

Cloud-init configures the node on first boot (`packaging/cloud-init/cmo-node.yaml`). Packaging the OVA descriptor, and building the AWS, Azure and GCP machine images, are on the roadmap.

## What was verified

| Check | How |
|---|---|
| Detection for all nine platforms, NIC and clock advice, balloon and guest-agent checks | unit tests with fixture sysfs trees (`internal/platform`) |
| Stun guard | unit test with a fake clock |
| qcow2 boot | the Debian 12 cloud image booted under QEMU (software emulation, no KVM) with cloud-init; \`cmo-agent platform\` reported \`kvm\`, virtio_net, and qemu-guest-agent missing |
| VHDX boot | the same image converted to VHDX booted with Hyper-V SMBIOS strings; reported \`hyperv\`, recommended hv_netvsc over the emulated virtio NIC, and flagged hyperv-daemons as missing |
| streamOptimized VMDK | converted and booted through a qcow2 overlay with VMware SMBIOS strings; the PR has the result |
| Real VMware, Hyper-V, Nutanix, XCP-ng and cloud hosts | not tested; detection there relies on documented DMI strings |
