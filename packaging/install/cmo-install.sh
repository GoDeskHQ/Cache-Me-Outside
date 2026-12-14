#!/usr/bin/env bash
# Install cmod and/or cmo-agent from release binaries on Debian or Ubuntu,
# inside a Proxmox LXC container, a VM on any hypervisor, or bare metal.
#
#   cmo-install.sh --from-dir DIR [--cmod] [--agent] [--guest-tools]
#
# DIR holds the release files (cmod_linux_<arch>, cmo-agent_linux_<arch>,
# SHA256SUMS). Checksums are verified before anything is installed. Releases
# are private, so fetch them with your own token first; this script never
# downloads or stores credentials.
set -euo pipefail

from="" want_cmod=0 want_agent=0 guest=0
while [ $# -gt 0 ]; do
  case "$1" in
    --from-dir) from="$2"; shift 2 ;;
    --cmod) want_cmod=1; shift ;;
    --agent) want_agent=1; shift ;;
    --guest-tools) guest=1; shift ;;
    -h|--help) sed -n '2,12p' "$0"; exit 0 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
done
[ -n "$from" ] || { echo "--from-dir is required" >&2; exit 2; }
[ "$want_cmod$want_agent" != "00" ] || want_agent=1
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }

case "$(uname -m)" in
  x86_64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) echo "unsupported architecture $(uname -m)" >&2; exit 1 ;;
esac
here="$(cd "$(dirname "$0")" && pwd)"

verify() {
  (cd "$from" && grep -E " $1$" SHA256SUMS | sha256sum -c --quiet -) || { echo "checksum mismatch for $1" >&2; exit 1; }
}

unit_src() {
  if [ -f "$here/../systemd/$1" ]; then echo "$here/../systemd/$1"; else echo "$here/$1"; fi
}

install_one() { # name binary unit envdir
  local name="$1" bin="$2" unit="$3" envdir="$4"
  verify "$bin"
  install -m 0755 "$from/$bin" "/usr/local/bin/$name"
  id "$name" >/dev/null 2>&1 || useradd --system --home-dir "/var/lib/$name" --shell /usr/sbin/nologin "$name"
  install -d -m 0750 -o root -g "$name" "$envdir"
  if [ ! -f "$envdir/environment" ]; then
    install -m 0640 -o root -g "$name" /dev/null "$envdir/environment"
    echo "# Fill in before starting $name. See the Proxmox and hypervisor docs." > "$envdir/environment"
  fi
  install -m 0644 "$(unit_src "$unit")" "/etc/systemd/system/$unit"
  echo "installed $name ($("/usr/local/bin/$name" version 2>/dev/null || echo unknown))"
}

[ "$want_cmod" = 1 ] && install_one cmod "cmod_linux_$arch" cmod.service /etc/cmod
[ "$want_agent" = 1 ] && install_one cmo-agent "cmo-agent_linux_$arch" cmo-agent.service /etc/cmo-agent
if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  systemctl daemon-reload
  echo "units installed; edit the environment files, then: systemctl enable --now cmod cmo-agent"
fi
if [ "$guest" = 1 ]; then
  "$here/cmo-guest-tools" install
fi
if [ -x /usr/local/bin/cmo-agent ]; then
  /usr/local/bin/cmo-agent platform || true
fi
