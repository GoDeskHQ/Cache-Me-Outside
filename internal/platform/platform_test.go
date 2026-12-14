package platform

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for p, c := range files {
		fp := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(p, "/") {
			if err := os.MkdirAll(fp, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(fp, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const meminfo64G = "MemTotal:       65536000 kB\nMemFree: 1 kB\n"

func TestHypervisors(t *testing.T) {
	cases := []struct {
		vendor, product, asset, want, nic, agent string
	}{
		{"QEMU", "Standard PC (Q35 + ICH9, 2009)", "", "kvm", "virtio_net", "qemu-guest-agent"},
		{"Proxmox", "Proxmox VE VM", "", "proxmox", "virtio_net", "qemu-guest-agent"},
		{"VMware, Inc.", "VMware20,1", "", "vmware", "vmxnet3", "open-vm-tools"},
		{"Microsoft Corporation", "Virtual Machine", "", "hyperv", "hv_netvsc", "hyperv-daemons"},
		{"Microsoft Corporation", "Virtual Machine", "7783-7084-3265-9085-8269-3286-77", "azure", "hv_netvsc", "waagent"},
		{"Nutanix", "AHV", "", "nutanix-ahv", "virtio_net", "qemu-guest-agent"},
		{"Xen", "HVM domU", "", "xen", "vif", "xe-guest-utilities"},
		{"Amazon EC2", "m7i.large", "", "aws", "ena", "amazon-ssm-agent"},
		{"Google", "Google Compute Engine", "", "gcp", "gve", "google-guest-agent"},
	}
	for _, c := range cases {
		root := tree(t, map[string]string{
			"sys/class/dmi/id/sys_vendor": c.vendor, "sys/class/dmi/id/product_name": c.product,
			"sys/class/dmi/id/chassis_asset_tag": c.asset, "proc/meminfo": meminfo64G,
			"sys/class/net/eth0/device/driver": c.nic, "proc/1/environ": "PATH=/bin\x00",
		})
		in := Detect(root)
		if in.Hypervisor != c.want || in.Container != "none" {
			t.Fatalf("%s: got %s/%s", c.vendor, in.Hypervisor, in.Container)
		}
		if in.GuestAgent.Package != c.agent || in.GuestAgent.Installed {
			t.Fatalf("%s: agent %+v", c.want, in.GuestAgent)
		}
		for _, a := range in.Advice {
			if strings.Contains(a, "Interface eth0") {
				t.Fatalf("%s: paravirtual NIC flagged: %s", c.want, a)
			}
		}
	}
}

func TestWrongNICAndClockAdvice(t *testing.T) {
	root := tree(t, map[string]string{
		"sys/class/dmi/id/sys_vendor": "VMware, Inc.", "proc/meminfo": meminfo64G,
		"sys/class/net/ens192/device/driver":                                "e1000",
		"sys/devices/system/clocksource/clocksource0/current_clocksource":   "hpet",
		"sys/devices/system/clocksource/clocksource0/available_clocksource": "tsc hpet acpi_pm",
		"sys/module/vmw_balloon/":                                           "", "usr/bin/vmtoolsd": "",
	})
	in := Detect(root)
	j := strings.Join(in.Advice, "\n")
	for _, w := range []string{"ens192 uses e1000; vmxnet3", "Clock source is hpet; tsc", "balloon driver (vmw_balloon)"} {
		if !strings.Contains(j, w) {
			t.Fatalf("missing %q in:\n%s", w, j)
		}
	}
	if !in.GuestAgent.Installed || strings.Contains(j, "not installed") {
		t.Fatalf("open-vm-tools should be found: %+v", in.GuestAgent)
	}
}

func TestLXCMemory(t *testing.T) {
	base := map[string]string{
		"proc/1/environ": "container=lxc\x00", "proc/meminfo": meminfo64G,
		"sys/fs/cgroup/cgroup.controllers": "cpu memory", "proc/self/cgroup": "0::/\n",
		"sys/fs/cgroup/memory.max": "1073741824", "sys/fs/cgroup/cpu.max": "200000 100000",
		"proc/cpuinfo": strings.Repeat("processor\t: 0\n", 16),
	}
	// Unprivileged, no lxcfs: meminfo shows the host.
	f := map[string]string{"proc/self/uid_map": "         0     100000      65536\n"}
	for k, v := range base {
		f[k] = v
	}
	in := Detect(tree(t, f))
	if in.Container != "lxc" || in.Privileged == nil || *in.Privileged {
		t.Fatalf("container %s privileged %v", in.Container, in.Privileged)
	}
	if in.Memory.Effective != 1<<30 || in.Memory.Source != "cgroup" || in.Memory.Lxcfs || in.Memory.CgroupVer != 2 {
		t.Fatalf("memory %+v", in.Memory)
	}
	if in.CPUs != 2 {
		t.Fatalf("cpus %d", in.CPUs)
	}
	if !strings.Contains(strings.Join(in.Advice, " "), "without lxcfs") {
		t.Fatalf("advice %v", in.Advice)
	}
	// Privileged with lxcfs.
	f["proc/self/uid_map"] = "         0          0 4294967295\n"
	f["proc/meminfo"] = "MemTotal:        1048576 kB\n"
	f["proc/self/mountinfo"] = "100 90 0:50 /proc/meminfo /proc/meminfo rw,nosuid - fuse.lxcfs lxcfs rw\n"
	in = Detect(tree(t, f))
	if !*in.Privileged || !in.Memory.Lxcfs || in.Memory.Effective != 1<<30 {
		t.Fatalf("privileged lxcfs: %+v %v", in.Memory, *in.Privileged)
	}
	if strings.Contains(strings.Join(in.Advice, " "), "without lxcfs") {
		t.Fatal("lxcfs present but advised")
	}
	// Nested cgroup path, no limit at the root.
	delete(f, "sys/fs/cgroup/memory.max")
	f["proc/self/cgroup"] = "0::/system.slice/cmod.service\n"
	f["sys/fs/cgroup/system.slice/cmod.service/memory.max"] = "536870912"
	in = Detect(tree(t, f))
	if in.Memory.Effective != 512<<20 {
		t.Fatalf("nested %+v", in.Memory)
	}
}

func TestBareMetal(t *testing.T) {
	in := Detect(tree(t, map[string]string{"proc/meminfo": meminfo64G, "proc/cpuinfo": "processor : 0\nflags : fpu\n"}))
	if in.Hypervisor != "none" || in.Memory.Effective != 65536000*1024 || len(in.Advice) != 0 {
		t.Fatalf("%+v", in)
	}
}

func TestStunGuard(t *testing.T) {
	now := time.Unix(1000, 0)
	g := &StunGuard{Interval: time.Second, Now: func() time.Time { return now }}
	g.Tick()
	now = now.Add(time.Second)
	if _, s := g.Tick(); s || g.Settling() {
		t.Fatal("normal tick flagged")
	}
	now = now.Add(9 * time.Second) // migration stun
	d, s := g.Tick()
	if !s || d != 8*time.Second || !g.Settling() {
		t.Fatalf("stun not seen: %v %v", d, s)
	}
	now = now.Add(61 * time.Second)
	if g.Settling() {
		t.Fatal("still settling after grace")
	}
}
