#!/usr/bin/env bash
# Create a Proxmox VE LXC container for a Cache Me Outside node and install
# cmod and/or cmo-agent in it. Run on a Proxmox VE node as root.
#
#   cmo-proxmox-lxc.sh --vmid 210 --from-dir DIR [options]
#
#   --vmid N            container id (required)
#   --from-dir DIR      release files (binaries + SHA256SUMS) on this node (required)
#   --hostname NAME     default cmo-<vmid>
#   --template VOLID    default: newest debian-12-standard in local:vztmpl
#   --storage ID        rootfs storage (default local-lvm)
#   --disk GB           rootfs size (default 8)
#   --memory MB         memory limit; caches are sized from it (default 2048)
#   --swap MB           default 0 (swap hurts cache latency)
#   --cores N           default 2
#   --bridge NAME       default vmbr0
#   --vlan TAG          802.1Q tag on the bridge port
#   --ip CIDR|dhcp      default dhcp
#   --gw ADDR           gateway for a static --ip
#   --data-mp STORAGE:GB  extra volume mounted at /var/lib for persistence
#   --privileged        privileged container (default unprivileged)
#   --cmod / --agent    what to install (default --agent)
#   --onboot / --ha     start at boot / add to Proxmox HA as ct:<vmid>
#
# Nothing here assumes a network range; pass your own. Keep Docker-created or
# CMO-pinned subnets out of 192.168.0.0/16 so they never overlap a LAN.
set -euo pipefail

vmid="" from="" host="" tmpl="" storage=local-lvm disk=8 mem=2048 swap=0 cores=2
bridge=vmbr0 vlan="" ip=dhcp gw="" datamp="" priv=0 what=() onboot=0 ha=0
while [ $# -gt 0 ]; do
  case "$1" in
    --vmid) vmid="$2"; shift 2 ;;
    --from-dir) from="$2"; shift 2 ;;
    --hostname) host="$2"; shift 2 ;;
    --template) tmpl="$2"; shift 2 ;;
    --storage) storage="$2"; shift 2 ;;
    --disk) disk="$2"; shift 2 ;;
    --memory) mem="$2"; shift 2 ;;
    --swap) swap="$2"; shift 2 ;;
    --cores) cores="$2"; shift 2 ;;
    --bridge) bridge="$2"; shift 2 ;;
    --vlan) vlan="$2"; shift 2 ;;
    --ip) ip="$2"; shift 2 ;;
    --gw) gw="$2"; shift 2 ;;
    --data-mp) datamp="$2"; shift 2 ;;
    --privileged) priv=1; shift ;;
    --cmod) what+=(--cmod); shift ;;
    --agent) what+=(--agent); shift ;;
    --onboot) onboot=1; shift ;;
    --ha) ha=1; shift ;;
    -h|--help) sed -n '2,27p' "$0"; exit 0 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
done
[ -n "$vmid" ] && [ -n "$from" ] || { echo "--vmid and --from-dir are required" >&2; exit 2; }
command -v pct >/dev/null || { echo "pct not found: run this on a Proxmox VE node" >&2; exit 1; }
[ ${#what[@]} -gt 0 ] || what=(--agent)
host="${host:-cmo-$vmid}"
if [ -z "$tmpl" ]; then
  tmpl="$(pveam list local 2>/dev/null | awk '/debian-12-standard/ {print $1}' | sort | tail -1)"
  if [ -z "$tmpl" ]; then
    pveam update >/dev/null
    t="$(pveam available --section system | awk '/debian-12-standard/ {print $2}' | sort | tail -1)"
    pveam download local "$t"
    tmpl="local:vztmpl/$t"
  fi
fi

net="name=eth0,bridge=$bridge,firewall=1"
[ -n "$vlan" ] && net="$net,tag=$vlan"
if [ "$ip" = dhcp ]; then net="$net,ip=dhcp"; else net="$net,ip=$ip"; [ -n "$gw" ] && net="$net,gw=$gw"; fi

args=(--hostname "$host" --cores "$cores" --memory "$mem" --swap "$swap"
  --rootfs "$storage:$disk" --net0 "$net" --unprivileged "$((1 - priv))"
  --features "nesting=1" --onboot "$onboot" --tags cmo)
[ -n "$datamp" ] && args+=(--mp0 "$datamp,mp=/var/lib,backup=1")
pct create "$vmid" "$tmpl" "${args[@]}"
pct start "$vmid"
for _ in $(seq 1 30); do pct exec "$vmid" -- true 2>/dev/null && break; sleep 1; done

here="$(cd "$(dirname "$0")" && pwd)"
pct exec "$vmid" -- mkdir -p /root/cmo-release /root/cmo-install
for f in "$from"/*; do pct push "$vmid" "$f" "/root/cmo-release/$(basename "$f")"; done
for f in "$here/../install/cmo-install.sh" "$here/../install/cmo-guest-tools" "$here/../systemd/cmod.service" "$here/../systemd/cmo-agent.service"; do
  pct push "$vmid" "$f" "/root/cmo-install/$(basename "$f")" --perms 0755
done
pct exec "$vmid" -- /root/cmo-install/cmo-install.sh --from-dir /root/cmo-release "${what[@]}"
[ "$ha" = 1 ] && ha-manager add "ct:$vmid" --state started --max_relocate 1 --max_restart 2
echo "container $vmid ready; edit /etc/cmo-agent/environment (and /etc/cmod/environment) inside it, then systemctl enable --now the units"
