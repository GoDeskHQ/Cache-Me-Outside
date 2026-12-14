#!/usr/bin/env bash
# Create a Proxmox VE (or any qm-managed KVM) VM for a Cache Me Outside node from
# a cloud image, with cloud-init, the QEMU guest agent, virtio NIC and disk.
# Run on a Proxmox VE node as root.
#
#   cmo-proxmox-vm.sh --vmid 310 --image FILE.qcow2 [options]
#
#   --image FILE        a CMO qcow2 (packaging/images) or a Debian 12 genericcloud image
#   --storage ID        disk storage (default local-lvm)
#   --snippets ID       storage with snippets content for cloud-init (default local)
#   --user-data FILE    cloud-init user-data (default packaging/cloud-init/cmo-node.yaml)
#   --memory MB         default 4096 (balloon is disabled: the cache owns its memory)
#   --cores N           default 2
#   --bridge NAME / --vlan TAG / --ip CIDR|dhcp / --gw ADDR
#   --ha                add to Proxmox HA as vm:<vmid>
set -euo pipefail

vmid="" image="" storage=local-lvm snippets=local ud="" mem=4096 cores=2 bridge=vmbr0 vlan="" ip=dhcp gw="" ha=0 name=""
here="$(cd "$(dirname "$0")" && pwd)"
while [ $# -gt 0 ]; do
  case "$1" in
    --vmid) vmid="$2"; shift 2 ;;
    --name) name="$2"; shift 2 ;;
    --image) image="$2"; shift 2 ;;
    --storage) storage="$2"; shift 2 ;;
    --snippets) snippets="$2"; shift 2 ;;
    --user-data) ud="$2"; shift 2 ;;
    --memory) mem="$2"; shift 2 ;;
    --cores) cores="$2"; shift 2 ;;
    --bridge) bridge="$2"; shift 2 ;;
    --vlan) vlan="$2"; shift 2 ;;
    --ip) ip="$2"; shift 2 ;;
    --gw) gw="$2"; shift 2 ;;
    --ha) ha=1; shift ;;
    -h|--help) sed -n '2,17p' "$0"; exit 0 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
done
[ -n "$vmid" ] && [ -n "$image" ] || { echo "--vmid and --image are required" >&2; exit 2; }
command -v qm >/dev/null || { echo "qm not found: run this on a Proxmox VE node" >&2; exit 1; }
ud="${ud:-$here/../cloud-init/cmo-node.yaml}"
name="${name:-cmo-$vmid}"

net="virtio,bridge=$bridge,firewall=1"
[ -n "$vlan" ] && net="$net,tag=$vlan"
qm create "$vmid" --name "$name" --memory "$mem" --balloon 0 --cores "$cores" --cpu host \
  --numa 1 --machine q35 --bios ovmf --efidisk0 "$storage:0,efitype=4m,pre-enrolled-keys=0" \
  --scsihw virtio-scsi-single --net0 "$net" --agent enabled=1,fstrim_cloned_disks=1 \
  --serial0 socket --vga serial0 --ostype l26 --tags cmo --onboot 1
qm set "$vmid" --scsi0 "$storage:0,import-from=$(readlink -f "$image"),discard=on,iothread=1,ssd=1"
qm set "$vmid" --boot order=scsi0 --ide2 "$storage:cloudinit"
if [ "$ip" = dhcp ]; then qm set "$vmid" --ipconfig0 ip=dhcp; else qm set "$vmid" --ipconfig0 "ip=$ip${gw:+,gw=$gw}"; fi
snipdir="$(pvesm path "$snippets:snippets/x" 2>/dev/null | xargs dirname)"
install -m 0600 "$ud" "$snipdir/cmo-$vmid-user.yaml"
qm set "$vmid" --cicustom "user=$snippets:snippets/cmo-$vmid-user.yaml"
qm start "$vmid"
[ "$ha" = 1 ] && ha-manager add "vm:$vmid" --state started --max_relocate 1 --max_restart 2
echo "VM $vmid started; qm agent $vmid ping succeeds once the guest agent is up"
