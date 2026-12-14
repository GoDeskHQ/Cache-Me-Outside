#!/usr/bin/env bash
# Boot a CMO image under QEMU and check cmo-agent's platform report.
#
#   packaging/images/smoke-boot.sh IMAGE AGENT_BINARY EXPECT_HYPERVISOR [VENDOR] [PRODUCT]
#
# IMAGE may be .qcow2, .vhdx or .ova (the VMDK inside is booted through a qcow2
# overlay, because streamOptimized VMDKs are read-only to QEMU). VENDOR and
# PRODUCT set the SMBIOS strings so the guest sees, for example, VMware or
# Hyper-V hardware. Uses KVM when /dev/kvm is usable, otherwise software
# emulation (slower). Exits 0 when the report names EXPECT_HYPERVISOR.
set -euo pipefail
img="$1" agent="$2" expect="$3" vendor="${4:-QEMU}" product="${5:-Standard PC (i440FX + PIIX, 1996)}"
work="$(mktemp -d)"; trap 'rm -rf "$work"' EXIT
mkdir -p "$work/payload"; cp "$agent" "$work/payload/cmo-agent"; chmod +x "$work/payload/cmo-agent"
cat > "$work/user-data" <<'EOF'
#cloud-config
runcmd:
  - [ sh, -c, "mkdir -p /mnt/p && mount -L CMOPAYLOAD /mnt/p && echo CMO-PLATFORM-BEGIN > /dev/ttyS0 && /mnt/p/cmo-agent platform > /dev/ttyS0 2>&1; echo CMO-PLATFORM-END > /dev/ttyS0; poweroff" ]
EOF
printf 'instance-id: cmo-smoke\nlocal-hostname: cmo-smoke\n' > "$work/meta-data"
genisoimage -quiet -o "$work/seed.iso" -V cidata -J -r "$work/user-data" "$work/meta-data"
genisoimage -quiet -o "$work/payload.iso" -V CMOPAYLOAD -J -r "$work/payload"
case "$img" in
  *.ova) tar -C "$work" -xf "$img"; vmdk="$(ls "$work"/*.vmdk)"
         (cd "$work" && sed -E 's/^SHA256\((.*)\)= (.*)$/\2  \1/' ./*.mf | sha256sum -c --quiet)
         qemu-img create -q -f qcow2 -b "$vmdk" -F vmdk "$work/disk.qcow2" ;;
  *.vhdx) qemu-img create -q -f qcow2 -b "$(readlink -f "$img")" -F vhdx "$work/disk.qcow2" ;;
  *) qemu-img create -q -f qcow2 -b "$(readlink -f "$img")" -F qcow2 "$work/disk.qcow2" ;;
esac
accel=tcg; [ -w /dev/kvm ] && accel=kvm
timeout "${SMOKE_TIMEOUT:-900}" qemu-system-x86_64 -accel "$accel" -m 1024 -smp 2 -nographic -no-reboot \
  -smbios "type=1,manufacturer=${vendor//,/,,},product=${product//,/,,}" \
  -drive "file=$work/disk.qcow2,if=virtio" -drive "file=$work/seed.iso,media=cdrom,index=1" -drive "file=$work/payload.iso,media=cdrom,index=2" \
  -netdev user,id=n0 -device virtio-net-pci,netdev=n0 -serial "file:$work/serial.log" -monitor none >/dev/null 2>&1 || true
python3 - "$work/serial.log" "$expect" <<'PY'
import json, sys
t = open(sys.argv[1], errors="ignore").read().replace("\r", "")
if "CMO-PLATFORM-END" not in t:
    print("no platform report on the serial console"); sys.exit(1)
b = t[t.index("CMO-PLATFORM-BEGIN"):t.index("CMO-PLATFORM-END")]
d = json.loads(b[b.index("{"):b.rindex("}") + 1])
print("hypervisor=%s nics=%s guest_agent=%s advice=%d" % (d["hypervisor"], d.get("nics"), d["guest_agent"].get("package", "-"), len(d["advice"])))
sys.exit(0 if d["hypervisor"] == sys.argv[2] else 1)
PY
