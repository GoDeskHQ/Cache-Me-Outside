#!/usr/bin/env bash
# Build Cache Me Outside VM images from a Debian 12 genericcloud qcow2.
#
#   packaging/images/build-images.sh BASE.qcow2 OUTDIR [VERSION]
#
# Writes, from the same disk:
#   cmo-node-<v>.qcow2   Proxmox VE, KVM/libvirt, Nutanix AHV, XCP-ng (import)
#   cmo-node-<v>.vhdx    Hyper-V and Azure Stack HCI
#   cmo-node-<v>.ova     VMware vSphere/ESXi (OVF 1.0 + streamOptimized VMDK + SHA256 manifest)
#   SHA256SUMS
# Nodes are configured on first boot by cloud-init (packaging/cloud-init/cmo-node.yaml).
# On VMware the OVA exposes a "user-data" vApp property that cloud-init's OVF
# datasource reads, so the same file works there.
set -euo pipefail
base="${1:?base qcow2}" out="${2:?output dir}" ver="${3:-dev}"
here="$(cd "$(dirname "$0")" && pwd)"
command -v qemu-img >/dev/null || { echo "qemu-img is required" >&2; exit 1; }
mkdir -p "$out"
name="cmo-node-$ver"
qemu-img convert -O qcow2 -c "$base" "$out/$name.qcow2"
qemu-img resize -q "$out/$name.qcow2" 8G
qemu-img convert -O vhdx -o subformat=dynamic "$out/$name.qcow2" "$out/$name.vhdx"
work="$(mktemp -d)"; trap 'rm -rf "$work"' EXIT
qemu-img convert -O vmdk -o subformat=streamOptimized,adapter_type=lsilogic "$out/$name.qcow2" "$work/$name-disk1.vmdk"
capacity="$(qemu-img info --output=json "$out/$name.qcow2" | python3 -c 'import json,sys; print(json.load(sys.stdin)["virtual-size"])')"
size="$(stat -c %s "$work/$name-disk1.vmdk")"
sed -e "s/@NAME@/$name/g" -e "s/@VERSION@/$ver/g" -e "s/@CAPACITY@/$capacity/g" -e "s/@SIZE@/$size/g" "$here/cmo-node.ovf.in" > "$work/$name.ovf"
(cd "$work" && for f in "$name.ovf" "$name-disk1.vmdk"; do printf 'SHA256(%s)= %s\n' "$f" "$(sha256sum "$f" | cut -d' ' -f1)"; done > "$name.mf")
# OVA = tar with the descriptor first, then manifest and disk (OVF spec order).
tar -C "$work" --format=ustar -cf "$out/$name.ova" "$name.ovf" "$name.mf" "$name-disk1.vmdk"
(cd "$out" && sha256sum "$name.qcow2" "$name.vhdx" "$name.ova" > SHA256SUMS)
ls -l "$out"
