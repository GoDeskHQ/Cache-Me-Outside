# Hyper-V Manager & Failover Cluster Monitoring

Cache Me Outside integrates with standalone **Hyper-V** hosts and **Windows Server Failover Clusters** (including SCVMM and Windows Admin Center environments) using a read-only telemetry bridge (`deploy/vm/hyperv-monitor.ps1`) and the native `hyperv` provider in `cmod`.

## 1. What Is Collected (Read-Only)

- **Host nodes:** status (`online`, `maintenance`, `offline`), CPU utilization, used/total memory, and uptime.
- **VM guests:** ID, name, host node, power state, CPU, assigned/max memory, uptime, tags parsed from VM Notes, live-migration/checkpoint lock state, and Failover Cluster HA state.
- **Storage headroom:** free bytes and capacity on the volume backing each VM's VHDX. `cmod` raises a warning automatically when free space drops below **15%** or **2 GiB**.
- **Anti-affinity & HA quorum:** `cmod` warns when multiple Cache Me Outside nodes run on the same Hyper-V host or when a guest enters live migration or HA error state.

## 2. Tagging Cache Me Outside VMs in Hyper-V

Add `tags:cmo` (or `tags:cmo,prod`) to the **Notes** field of each Cache Me Outside VM in Hyper-V Manager or via PowerShell:

```powershell
Set-VM -Name "cmo-primary" -Notes "tags:cmo,prod"
```

## 3. Mode A: Prometheus Textfile Collector (Scheduled Task)

If the Hyper-V host already runs `windows_exporter` with the textfile collector enabled, run `hyperv-monitor.ps1` every 30–60 seconds:

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File C:\ProgramData\cmo\hyperv-monitor.ps1 `
  -PrometheusTextfile "C:\ProgramData\windows_exporter\textfile_inputs\cmo_hyperv.prom"
```

Emitted metrics:
- `cmo_hyperv_host_cpu_ratio{host="..."}`
- `cmo_hyperv_host_memory_used_bytes{host="..."}`
- `cmo_hyperv_host_memory_total_bytes{host="..."}`
- `cmo_hyperv_vm_running{host="...",vm="..."}`
- `cmo_hyperv_vm_cpu_ratio{host="...",vm="..."}`
- `cmo_hyperv_vm_memory_used_bytes{host="...",vm="..."}`
- `cmo_hyperv_vm_vhdx_free_bytes{host="...",vm="..."}`

## 4. Mode B: Read-Only HTTP Bridge for `cmod` and Prometheus

Run the bridge on loopback with a strong Bearer token and expose it through your local TLS reverse proxy (IIS, Caddy, or Traefik) on the management network:

```powershell
$env:CMO_HYPERV_MONITOR_TOKEN = "<generate-32-byte-random-token>"
powershell.exe -NoProfile -ExecutionPolicy Bypass -File C:\ProgramData\cmo\hyperv-monitor.ps1 -ServePort 9443
```

Endpoints (all `GET`-only):
- `/api/v1/snapshot` — JSON payload consumed by `cmod` (`Authorization: Bearer <token>`).
- `/metrics` — Prometheus exposition format (`Authorization: Bearer <token>`).
- `/healthz` — Liveness check (`{"status":"ok"}`).

## 5. Connecting to the Cache Me Outside Dashboard (`cmod`)

1. Open **Monitoring → Hypervisors** (or `POST /api/monitoring/hypervisors`).
2. Choose kind **`hyperv`**.
3. Set **Base URL** to your TLS reverse proxy URL (for example `https://hv-mon.lab.internal`).
4. Leave **User** blank for Bearer auth and enter the token in **Secret** (or provide Basic auth credentials if your reverse proxy enforces Basic auth).
5. On a self-hosted `cmod` reaching private RFC 1918 addresses, set `CMO_HYPERVISOR_ALLOW_PRIVATE=true`.

## 6. Security Notes

- Run the collector under a dedicated read-only monitoring account; never expose the loopback listener directly on `0.0.0.0`.
- Always terminate TLS 1.2+ in front of `-ServePort` and rotate `CMO_HYPERV_MONITOR_TOKEN` periodically.
