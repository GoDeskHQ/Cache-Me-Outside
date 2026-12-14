package platform

import (
	"fmt"
	"slices"
	"strings"
)

// PreferredClock is the clock source each hypervisor should use.
var PreferredClock = map[string][]string{
	"kvm": {"kvm-clock"}, "proxmox": {"kvm-clock"}, "nutanix-ahv": {"kvm-clock"}, "gcp": {"kvm-clock"},
	"vmware": {"tsc"}, "aws": {"tsc", "kvm-clock"}, "hyperv": {"hyperv_clocksource_tsc_page"},
	"azure": {"hyperv_clocksource_tsc_page"}, "xen": {"tsc", "xen"},
}

// PreferredNIC is the paravirtual NIC driver for each hypervisor.
var PreferredNIC = map[string][]string{
	"kvm": {"virtio_net"}, "proxmox": {"virtio_net"}, "nutanix-ahv": {"virtio_net"}, "gcp": {"virtio_net", "gve"},
	"vmware": {"vmxnet3"}, "hyperv": {"hv_netvsc"}, "azure": {"hv_netvsc", "mlx5_core", "mana"},
	"xen": {"vif", "xen-netfront"}, "aws": {"ena"},
}

// advise turns a detected host into short, actionable tuning notes.
func advise(in Info) []string {
	a := []string{}
	m := in.Memory
	if in.Container != "none" {
		if in.Container == "lxc" && !m.Lxcfs && m.CgroupLimit > 0 && m.MemTotal > m.CgroupLimit {
			a = append(a, fmt.Sprintf("LXC without lxcfs: /proc/meminfo shows the host's %s but the container limit is %s. CMO sizes caches from the cgroup limit; install lxcfs on the host so other tools see the right value.", human(m.MemTotal), human(m.CgroupLimit)))
		}
		if m.CgroupLimit == 0 {
			a = append(a, "No memory limit is set on this container. Set one (for example pct set <id> --memory) so maxmemory is sized for the container, not the host.")
		}
		if in.Container == "lxc" && in.Privileged != nil && *in.Privileged {
			a = append(a, "Privileged LXC container: prefer an unprivileged container unless a feature needs host uid 0.")
		}
		return a
	}
	if in.Hypervisor == "none" || in.Hypervisor == "unknown" {
		return a
	}
	if want, ok := PreferredClock[in.Hypervisor]; ok && in.ClockSource != "" && !slices.Contains(want, in.ClockSource) {
		avail := []string{}
		for _, w := range want {
			if slices.Contains(in.ClockChoices, w) {
				avail = append(avail, w)
			}
		}
		if len(avail) > 0 {
			a = append(a, fmt.Sprintf("Clock source is %s; %s is recommended on %s (echo %s > /sys/devices/system/clocksource/clocksource0/current_clocksource, or clocksource=%s on the kernel command line).", in.ClockSource, avail[0], Label(in.Hypervisor), avail[0], avail[0]))
		}
	}
	if in.Balloon != "" {
		a = append(a, "A memory balloon driver ("+in.Balloon+") is loaded. Reserve the VM's memory (no ballooning below maxmemory plus headroom) so the hypervisor cannot reclaim cache memory under pressure.")
	}
	if want, ok := PreferredNIC[in.Hypervisor]; ok {
		for n, d := range in.NICs {
			if !slices.Contains(want, d) && !strings.HasPrefix(d, "mlx") && d != "bridge" {
				a = append(a, fmt.Sprintf("Interface %s uses %s; %s is the paravirtual NIC on %s.", n, d, want[0], Label(in.Hypervisor)))
			}
		}
	}
	for _, d := range in.Disks {
		if d.Rotational && d.Driver != "" {
			a = append(a, fmt.Sprintf("Disk %s reports itself as rotational. Mark SSD-backed virtual disks as SSD so the guest uses the none/mq-deadline scheduler.", d.Name))
		}
	}
	if in.NUMANodes > 1 {
		a = append(a, fmt.Sprintf("%d NUMA nodes are visible. Size the VM to fit in one host NUMA node, or enable NUMA in the VM config so the guest sees the real topology.", in.NUMANodes))
	}
	if g := in.GuestAgent; g.Package != "" && !g.Installed {
		a = append(a, fmt.Sprintf("%s is not installed (package %s). It lets the hypervisor freeze the filesystem for snapshots, report the guest's IP and shut it down cleanly. Run cmo-guest-tools install.", g.Name, g.Package))
	}
	return a
}

// Label is a display name for a hypervisor id.
func Label(id string) string {
	switch id {
	case "kvm":
		return "KVM/QEMU"
	case "proxmox":
		return "Proxmox VE"
	case "vmware":
		return "VMware vSphere/ESXi"
	case "hyperv":
		return "Microsoft Hyper-V"
	case "xen":
		return "Xen/XCP-ng"
	case "nutanix-ahv":
		return "Nutanix AHV"
	case "aws":
		return "AWS (Nitro)"
	case "azure":
		return "Microsoft Azure"
	case "gcp":
		return "Google Cloud"
	case "virtualbox":
		return "VirtualBox"
	case "none":
		return "bare metal"
	}
	return id
}

func human(b int64) string {
	const g = 1 << 30
	if b >= g {
		return fmt.Sprintf("%.1f GiB", float64(b)/g)
	}
	return fmt.Sprintf("%d MiB", b>>20)
}
