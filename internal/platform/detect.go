// Package platform detects the hypervisor, container runtime and resource
// limits of the machine a Cache Me Outside process runs on, and turns them into
// tuning advice. Everything is read from a filesystem root so tests can point
// it at a fixture tree; production uses "/".
package platform

import (
	"bufio"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Info is what one host looks like to CMO.
type Info struct {
	Hypervisor   string            `json:"hypervisor"`           // none, kvm, proxmox, vmware, hyperv, xen, nutanix-ahv, aws, azure, gcp, virtualbox, unknown
	Vendor       string            `json:"vendor,omitempty"`     // DMI system vendor
	Product      string            `json:"product,omitempty"`    // DMI product name
	Container    string            `json:"container"`            // none, lxc, docker, podman, kubernetes, systemd-nspawn, other
	Privileged   *bool             `json:"privileged,omitempty"` // container only: true when uid 0 maps to host uid 0
	Memory       Memory            `json:"memory"`
	CPUs         int               `json:"cpus"`
	NUMANodes    int               `json:"numa_nodes"`
	ClockSource  string            `json:"clock_source,omitempty"`
	ClockChoices []string          `json:"clock_choices,omitempty"`
	Balloon      string            `json:"balloon,omitempty"` // driver name when a balloon device is bound
	MemHotplug   bool              `json:"memory_hotplug"`
	NICs         map[string]string `json:"nics,omitempty"` // interface -> driver
	Disks        []Disk            `json:"disks,omitempty"`
	GuestAgent   GuestAgent        `json:"guest_agent"`
	Advice       []string          `json:"advice"`
}

// Memory is the memory a process can really use.
type Memory struct {
	MemTotal    int64  `json:"meminfo_total_bytes"`          // /proc/meminfo MemTotal
	CgroupLimit int64  `json:"cgroup_limit_bytes,omitempty"` // 0 = no limit
	CgroupVer   int    `json:"cgroup_version,omitempty"`
	Lxcfs       bool   `json:"lxcfs"` // /proc/meminfo is virtualised by lxcfs
	Effective   int64  `json:"effective_bytes"`
	Source      string `json:"source"` // meminfo or cgroup
}

// Disk is one block device.
type Disk struct {
	Name       string `json:"name"`
	Driver     string `json:"driver,omitempty"`
	Scheduler  string `json:"scheduler,omitempty"`
	Rotational bool   `json:"rotational"`
}

// GuestAgent is the hypervisor's guest agent and whether it is installed.
type GuestAgent struct {
	Name      string `json:"name,omitempty"`
	Package   string `json:"package,omitempty"`
	Installed bool   `json:"installed"`
}

// Detect reads the host rooted at root ("/" in production).
func Detect(root string) Info {
	r := reader{root}
	in := Info{NICs: map[string]string{}, Advice: []string{}}
	in.Vendor = r.line("sys/class/dmi/id/sys_vendor")
	in.Product = r.line("sys/class/dmi/id/product_name")
	in.Hypervisor = r.hypervisor(in.Vendor, in.Product)
	in.Container = r.container()
	if in.Container != "none" {
		p := r.privileged()
		in.Privileged = p
	}
	in.Memory = r.memory()
	in.CPUs = r.cpus()
	in.NUMANodes = r.count("sys/devices/system/node", "node")
	in.ClockSource = r.line("sys/devices/system/clocksource/clocksource0/current_clocksource")
	if s := r.line("sys/devices/system/clocksource/clocksource0/available_clocksource"); s != "" {
		in.ClockChoices = strings.Fields(s)
	}
	in.Balloon = r.balloon()
	in.MemHotplug = r.exists("sys/devices/system/memory/auto_online_blocks")
	for _, n := range r.list("sys/class/net") {
		if d := r.driver("sys/class/net/" + n + "/device"); d != "" {
			in.NICs[n] = d
		}
	}
	for _, b := range r.list("sys/block") {
		if strings.HasPrefix(b, "loop") || strings.HasPrefix(b, "ram") || strings.HasPrefix(b, "zram") || strings.HasPrefix(b, "dm-") || strings.HasPrefix(b, "sr") || strings.HasPrefix(b, "fd") {
			continue
		}
		d := Disk{Name: b, Driver: r.driver("sys/block/" + b + "/device"), Rotational: r.line("sys/block/"+b+"/queue/rotational") == "1"}
		if s := r.line("sys/block/" + b + "/queue/scheduler"); s != "" {
			if i := strings.Index(s, "["); i >= 0 {
				if j := strings.Index(s[i:], "]"); j > 0 {
					s = s[i+1 : i+j]
				}
			}
			d.Scheduler = s
		}
		in.Disks = append(in.Disks, d)
	}
	in.GuestAgent = r.guestAgent(in.Hypervisor, in.Container)
	in.Advice = advise(in)
	return in
}

type reader struct{ root string }

func (r reader) p(rel string) string { return filepath.Join(r.root, rel) }

func (r reader) line(rel string) string {
	b, err := os.ReadFile(r.p(rel))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0])
}

func (r reader) read(rel string) string {
	b, _ := os.ReadFile(r.p(rel))
	return string(b)
}

func (r reader) exists(rel string) bool {
	_, err := os.Lstat(r.p(rel))
	return err == nil
}

func (r reader) list(rel string) []string {
	es, err := os.ReadDir(r.p(rel))
	if err != nil {
		return nil
	}
	out := []string{}
	for _, e := range es {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

func (r reader) count(rel, prefix string) int {
	n := 0
	for _, e := range r.list(rel) {
		if strings.HasPrefix(e, prefix) {
			if _, err := strconv.Atoi(strings.TrimPrefix(e, prefix)); err == nil {
				n++
			}
		}
	}
	return n
}

// driver resolves dev/driver (a symlink in sysfs, a plain file in fixtures).
func (r reader) driver(dev string) string {
	p := r.p(dev + "/driver")
	if t, err := os.Readlink(p); err == nil {
		return filepath.Base(t)
	}
	if s := r.line(dev + "/driver"); s != "" {
		return s
	}
	// virtio devices sit one level down (virtioN/driver) for some buses.
	if t, err := os.Readlink(p + "/.."); err == nil {
		return filepath.Base(t)
	}
	return ""
}

func (r reader) hypervisor(vendor, product string) string {
	v, p := strings.ToLower(vendor), strings.ToLower(product)
	asset := r.line("sys/class/dmi/id/chassis_asset_tag")
	bios := strings.ToLower(r.line("sys/class/dmi/id/bios_vendor"))
	switch {
	case strings.Contains(v, "amazon ec2") || strings.Contains(bios, "amazon ec2"):
		return "aws"
	case strings.Contains(p, "google compute engine") || strings.Contains(v, "google"):
		return "gcp"
	case strings.Contains(v, "microsoft") && asset == "7783-7084-3265-9085-8269-3286-77":
		return "azure"
	case strings.Contains(v, "microsoft") && strings.Contains(p, "virtual machine"):
		return "hyperv"
	case strings.Contains(v, "vmware"):
		return "vmware"
	case strings.Contains(v, "nutanix") || strings.Contains(p, "ahv"):
		return "nutanix-ahv"
	case strings.Contains(v, "proxmox") || strings.Contains(p, "proxmox"):
		return "proxmox"
	case strings.Contains(v, "xen") || strings.Contains(p, "hvm domu"):
		return "xen"
	case strings.Contains(p, "virtualbox") || strings.Contains(v, "innotek"):
		return "virtualbox"
	case strings.Contains(v, "qemu") || strings.Contains(p, "kvm") || strings.Contains(v, "red hat") || strings.Contains(p, "standard pc"):
		return "kvm"
	}
	if t := r.line("sys/hypervisor/type"); t == "xen" {
		return "xen"
	}
	if strings.Contains(r.read("proc/cpuinfo"), " hypervisor") {
		return "unknown"
	}
	return "none"
}

func (r reader) container() string {
	env := r.read("proc/1/environ")
	for _, kv := range strings.Split(env, "\x00") {
		if v, ok := strings.CutPrefix(kv, "container="); ok {
			return normContainer(v)
		}
	}
	if s := r.line("run/systemd/container"); s != "" {
		return normContainer(s)
	}
	if r.exists(".dockerenv") {
		return "docker"
	}
	if r.exists("run/.containerenv") {
		return "podman"
	}
	if r.exists("var/run/secrets/kubernetes.io") {
		return "kubernetes"
	}
	cg := r.read("proc/1/cgroup")
	switch {
	case strings.Contains(cg, "/lxc/") || strings.Contains(cg, "/lxc.payload"):
		return "lxc"
	case strings.Contains(cg, "/docker/") || strings.Contains(cg, "docker-"):
		return "docker"
	case strings.Contains(cg, "/kubepods"):
		return "kubernetes"
	}
	return "none"
}

func normContainer(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case "lxc", "lxc-libvirt":
		return "lxc"
	case "docker", "podman", "systemd-nspawn":
		return v
	case "oci":
		return "docker"
	}
	return "other"
}

// privileged reports whether container uid 0 is host uid 0 (a privileged LXC
// container). Unknown when uid_map is unreadable.
func (r reader) privileged() *bool {
	m := r.read("proc/self/uid_map")
	if m == "" {
		return nil
	}
	f := strings.Fields(strings.SplitN(m, "\n", 2)[0])
	if len(f) < 3 {
		return nil
	}
	p := f[0] == "0" && f[1] == "0"
	return &p
}

func (r reader) memory() Memory {
	m := Memory{Source: "meminfo"}
	sc := bufio.NewScanner(strings.NewReader(r.read("proc/meminfo")))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) >= 2 && f[0] == "MemTotal:" {
			kb, _ := strconv.ParseInt(f[1], 10, 64)
			m.MemTotal = kb * 1024
		}
	}
	// cgroup v2: the process's own cgroup, then the root of the namespace.
	if r.exists("sys/fs/cgroup/cgroup.controllers") {
		m.CgroupVer = 2
		rel := ""
		for _, l := range strings.Split(r.read("proc/self/cgroup"), "\n") {
			if p, ok := strings.CutPrefix(l, "0::"); ok {
				rel = strings.TrimSpace(p)
			}
		}
		for _, c := range []string{filepath.Join("sys/fs/cgroup", rel, "memory.max"), "sys/fs/cgroup/memory.max"} {
			if v := r.line(c); v != "" && v != "max" {
				if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
					m.CgroupLimit = n
					break
				}
			}
		}
	} else if v := r.line("sys/fs/cgroup/memory/memory.limit_in_bytes"); v != "" {
		m.CgroupVer = 1
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 && n < 1<<62 {
			m.CgroupLimit = n
		}
	}
	for _, l := range strings.Split(r.read("proc/self/mountinfo"), "\n") {
		f := strings.Fields(l)
		if len(f) > 4 && f[4] == "/proc/meminfo" && strings.Contains(l, "lxcfs") {
			m.Lxcfs = true
		}
	}
	m.Effective = m.MemTotal
	if m.CgroupLimit > 0 && (m.Effective == 0 || m.CgroupLimit < m.Effective) {
		m.Effective, m.Source = m.CgroupLimit, "cgroup"
	}
	return m
}

func (r reader) cpus() int {
	n := 0
	for _, l := range strings.Split(r.read("proc/cpuinfo"), "\n") {
		if strings.HasPrefix(l, "processor") {
			n++
		}
	}
	if q := strings.Fields(r.line("sys/fs/cgroup/cpu.max")); len(q) == 2 && q[0] != "max" {
		quota, _ := strconv.ParseFloat(q[0], 64)
		period, _ := strconv.ParseFloat(q[1], 64)
		if period > 0 {
			if c := int((quota + period - 1) / period); c > 0 && (n == 0 || c < n) {
				n = c
			}
		}
	}
	return n
}

func (r reader) balloon() string {
	for _, d := range []string{"virtio_balloon", "vmw_balloon", "hv_balloon", "xen-balloon"} {
		if r.exists("sys/bus/virtio/drivers/"+d) || r.exists("sys/module/"+d) {
			return d
		}
	}
	if r.exists("sys/devices/system/xen_memory") {
		return "xen-balloon"
	}
	return ""
}

var agents = map[string]GuestAgent{
	"kvm":         {Name: "QEMU guest agent", Package: "qemu-guest-agent"},
	"proxmox":     {Name: "QEMU guest agent", Package: "qemu-guest-agent"},
	"nutanix-ahv": {Name: "QEMU guest agent (Nutanix Guest Tools optional)", Package: "qemu-guest-agent"},
	"vmware":      {Name: "open-vm-tools", Package: "open-vm-tools"},
	"hyperv":      {Name: "Hyper-V integration services", Package: "hyperv-daemons"},
	"azure":       {Name: "Azure Linux agent", Package: "waagent"},
	"xen":         {Name: "Xen guest utilities", Package: "xe-guest-utilities"},
	"aws":         {Name: "SSM agent (optional)", Package: "amazon-ssm-agent"},
	"gcp":         {Name: "Google guest agent", Package: "google-guest-agent"},
}

var agentBins = map[string][]string{
	"qemu-guest-agent":   {"usr/sbin/qemu-ga", "usr/bin/qemu-ga"},
	"open-vm-tools":      {"usr/bin/vmtoolsd", "usr/sbin/vmtoolsd"},
	"hyperv-daemons":     {"usr/sbin/hv_kvp_daemon", "usr/libexec/hypervkvpd", "usr/sbin/hypervkvpd"},
	"waagent":            {"usr/sbin/waagent", "usr/bin/waagent"},
	"xe-guest-utilities": {"usr/sbin/xe-daemon", "opt/xensource/bin/xe-daemon", "usr/sbin/xe-linux-distribution"},
	"amazon-ssm-agent":   {"usr/bin/amazon-ssm-agent", "snap/bin/amazon-ssm-agent", "usr/sbin/amazon-ssm-agent"},
	"google-guest-agent": {"usr/bin/google_guest_agent", "usr/bin/google-guest-agent"},
}

func (r reader) guestAgent(hv, container string) GuestAgent {
	if container != "none" {
		return GuestAgent{} // the host's agent covers containers
	}
	g, ok := agents[hv]
	if !ok {
		return GuestAgent{}
	}
	for _, b := range agentBins[g.Package] {
		if r.exists(b) {
			g.Installed = true
		}
	}
	return g
}
