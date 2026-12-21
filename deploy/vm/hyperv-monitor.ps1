<#
.SYNOPSIS
    Cache Me Outside Hyper-V host, VM, VHDX, and Failover Cluster monitor.

.DESCRIPTION
    Read-only telemetry collector for Windows Server Hyper-V hosts and Failover
    Clusters (Hyper-V Manager / SCVMM / Windows Admin Center environments).
    Collects host CPU, memory, uptime, cluster quorum, VM power/CPU/memory/HA
    state, and VHDX volume headroom.

    Supports three output modes:
      1. -PrometheusTextfile <path>  Atomic .prom file for windows_exporter / Prometheus
      2. -JsonOut <path>             Write JSON snapshot matching cmod hv (kind: hyperv)
      3. -ServePort <port>           Read-only loopback HTTP server exposing:
                                       GET /api/v1/snapshot (cmod hv integration)
                                       GET /metrics         (Prometheus scrape)
                                       GET /healthz         (liveness)

.PARAMETER MatchTag
    Tag substring in VM Notes (e.g. "tags:cmo,prod" or "cmo") identifying Cache Me Outside guests.

.PARAMETER PrometheusTextfile
    Path to write Prometheus textfile metrics atomically (temp file + Move-Item -Force).

.PARAMETER JsonOut
    Optional path to write the cmod JSON snapshot.

.PARAMETER ServePort
    Optional loopback HTTP port (127.0.0.1:<port>) to serve /api/v1/snapshot and /metrics.
    Put behind a TLS reverse proxy (IIS/Traefik/Caddy) for remote cmod scraping.

.PARAMETER BearerTokenEnv
    Environment variable name holding the required Bearer token when -ServePort is used.
    Defaults to CMO_HYPERV_MONITOR_TOKEN.

.PARAMETER LowDiskPercent
    Warning threshold for free space on volumes hosting CMO VHDX files (default: 15).
#>
[CmdletBinding()]
param(
    [string]$MatchTag = "cmo",
    [string]$PrometheusTextfile = "",
    [string]$JsonOut = "",
    [int]$ServePort = 0,
    [string]$BearerTokenEnv = "CMO_HYPERV_MONITOR_TOKEN",
    [double]$LowDiskPercent = 15.0
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

function Parse-VmTags {
    param([string]$Notes)
    $tags = @()
    if ([string]::IsNullOrWhiteSpace($Notes)) { return $tags }
    foreach ($token in ($Notes -split '[\s,;]+')) {
        $clean = $token.Trim()
        if ($clean -match '^tags?:(.+)$') {
            $tags += ($Matches[1] -split ',')
        } elseif ($clean -ne '') {
            $tags += $clean
        }
    }
    return @($tags | Where-Object { $_ -ne '' } | Select-Object -Unique)
}

function Get-HostMetrics {
    $os = Get-CimInstance -ClassName Win32_OperatingSystem
    $cpuLoad = (Get-CimInstance -ClassName Win32_Processor | Measure-Object -Property LoadPercentage -Average).Average
    if ($null -eq $cpuLoad) { $cpuLoad = 0.0 }
    $memTotal = [int64]$os.TotalVisibleMemorySize * 1024
    $memFree  = [int64]$os.FreePhysicalMemory * 1024
    $memUsed  = [Math]::Max([int64]0, $memTotal - $memFree)
    $uptime   = [int64]((Get-Date) - $os.LastBootUpTime).TotalSeconds

    return [ordered]@{
        name      = $env:COMPUTERNAME
        status    = "Up"
        cpu       = [Math]::Round([double]$cpuLoad / 100.0, 4)
        mem_used  = $memUsed
        mem_total = $memTotal
        uptime    = $uptime
    }
}

function Get-ClusterInfo {
    $info = [ordered]@{ name = ""; quorum = "" }
    $nodes = @()
    $haByVm = @{}

    if (Get-Command -Name Get-Cluster -ErrorAction SilentlyContinue) {
        try {
            $cluster = Get-Cluster -ErrorAction Stop
            $cNodes = @(Get-ClusterNode -ErrorAction Stop)
            $upCount = @($cNodes | Where-Object { $_.State -eq 'Up' }).Count
            $info.name = [string]$cluster.Name
            $info.quorum = "quorate, $upCount/$($cNodes.Count) nodes up"
            foreach ($cn in $cNodes) {
                $nodes += [ordered]@{
                    name      = [string]$cn.Name
                    status    = [string]$cn.State
                    cpu       = 0.0
                    mem_used  = [int64]0
                    mem_total = [int64]0
                    uptime    = [int64]0
                }
            }
            foreach ($grp in @(Get-ClusterGroup -ErrorAction SilentlyContinue)) {
                $haByVm[[string]$grp.Name] = [string]$grp.State
            }
        } catch {
            # Standalone Hyper-V host without Failover Clustering configured.
        }
    }
    return @{ cluster = $info; nodes = $nodes; haByVm = $haByVm }
}

function Get-HyperVSnapshot {
    $localHost = Get-HostMetrics
    $cl = Get-ClusterInfo
    $nodes = @()
    if ($cl.nodes.Count -gt 0) {
        foreach ($n in $cl.nodes) {
            if ($n.name -ieq $localHost.name) {
                $nodes += $localHost
            } else {
                $nodes += $n
            }
        }
    } else {
        $nodes += $localHost
    }

    $vms = @()
    $warnings = @()
    $hvVms = @(Get-VM -ErrorAction Stop)
    foreach ($vm in $hvVms) {
        $tags = Parse-VmTags -Notes ([string]$vm.Notes)
        $lock = ""
        if ([string]$vm.Status -match 'Migrating') { $lock = "migrate" }
        elseif ([string]$vm.Status -match 'Checkpoint|Snapshot|Backing up') { $lock = "snapshot" }

        $haState = ""
        if ($cl.haByVm.ContainsKey([string]$vm.Name)) {
            $haState = switch ($cl.haByVm[[string]$vm.Name]) {
                "Online"  { "started" }
                "Failed"  { "error" }
                "Pending" { "migrate" }
                default   { $cl.haByVm[[string]$vm.Name].ToLowerInvariant() }
            }
        }

        $vhdxFree = [int64]-1
        $vhdxSize = [int64]0
        try {
            $drives = @(Get-VMHardDiskDrive -VMName $vm.Name -ErrorAction SilentlyContinue)
            foreach ($d in $drives) {
                if ([string]::IsNullOrWhiteSpace($d.Path)) { continue }
                $root = [System.IO.Path]::GetPathRoot($d.Path)
                if ($root) {
                    $vol = Get-CimInstance -ClassName Win32_LogicalDisk -Filter "DeviceID='$($root.TrimEnd('\'))'" -ErrorAction SilentlyContinue
                    if ($vol -and [int64]$vol.Size -gt 0) {
                        $vhdxSize = [int64]$vol.Size
                        $vhdxFree = [int64]$vol.FreeSpace
                        $pct = ([double]$vhdxFree / [double]$vhdxSize) * 100.0
                        if ($pct -lt $LowDiskPercent) {
                            $warnings += ("Volume {0} for VM {1} is below {2:N0}% free ({3:N1}% free)" -f $root, $vm.Name, $LowDiskPercent, $pct)
                        }
                        break
                    }
                }
            }
        } catch {
            # Non-fatal if VHDX resides on an inaccessible CSV path.
        }

        $vms += [ordered]@{
            id              = [string]$vm.Id
            name            = [string]$vm.Name
            node            = [string]$vm.ComputerName
            status          = [string]$vm.State
            cpu             = [Math]::Round([double]$vm.CPUUsage / 100.0, 4)
            mem_used        = [int64]$vm.MemoryAssigned
            mem_total       = [int64]([Math]::Max([int64]$vm.MemoryStartup, [int64]$vm.MemoryMaximum))
            uptime          = [int64]$vm.Uptime.TotalSeconds
            tags            = $tags
            lock            = $lock
            ha_state        = $haState
            vhdx_free_bytes = $vhdxFree
            vhdx_size_bytes = $vhdxSize
        }
    }

    return [ordered]@{
        captured_at = (Get-Date).ToUniversalTime().ToString("o")
        cluster     = $cl.cluster
        nodes       = $nodes
        vms         = $vms
        warnings    = $warnings
    }
}

function Format-PrometheusMetrics {
    param([hashtable]$Snap)
    $lines = [System.Collections.Generic.List[string]]::new()
    $lines.Add("# HELP cmo_hyperv_host_cpu_ratio Hyper-V host CPU utilization ratio (0..1).")
    $lines.Add("# TYPE cmo_hyperv_host_cpu_ratio gauge")
    $lines.Add("# HELP cmo_hyperv_host_memory_used_bytes Hyper-V host used memory in bytes.")
    $lines.Add("# TYPE cmo_hyperv_host_memory_used_bytes gauge")
    $lines.Add("# HELP cmo_hyperv_host_memory_total_bytes Hyper-V host total memory in bytes.")
    $lines.Add("# TYPE cmo_hyperv_host_memory_total_bytes gauge")
    foreach ($n in $Snap.nodes) {
        $lbl = 'host="' + ($n.name -replace '"', '\"') + '"'
        $lines.Add("cmo_hyperv_host_cpu_ratio{$lbl} $($n.cpu)")
        $lines.Add("cmo_hyperv_host_memory_used_bytes{$lbl} $($n.mem_used)")
        $lines.Add("cmo_hyperv_host_memory_total_bytes{$lbl} $($n.mem_total)")
    }

    $lines.Add("# HELP cmo_hyperv_vm_running Whether the Hyper-V VM is running (1) or not (0).")
    $lines.Add("# TYPE cmo_hyperv_vm_running gauge")
    $lines.Add("# HELP cmo_hyperv_vm_cpu_ratio Hyper-V VM CPU utilization ratio (0..1).")
    $lines.Add("# TYPE cmo_hyperv_vm_cpu_ratio gauge")
    $lines.Add("# HELP cmo_hyperv_vm_memory_used_bytes Hyper-V VM assigned memory in bytes.")
    $lines.Add("# TYPE cmo_hyperv_vm_memory_used_bytes gauge")
    $lines.Add("# HELP cmo_hyperv_vm_vhdx_free_bytes Free bytes on the volume backing the VM VHDX.")
    $lines.Add("# TYPE cmo_hyperv_vm_vhdx_free_bytes gauge")
    foreach ($v in $Snap.vms) {
        $running = if ($v.status -ieq "Running") { 1 } else { 0 }
        $lbl = 'host="' + ($v.node -replace '"', '\"') + '",vm="' + ($v.name -replace '"', '\"') + '"'
        $lines.Add("cmo_hyperv_vm_running{$lbl} $running")
        $lines.Add("cmo_hyperv_vm_cpu_ratio{$lbl} $($v.cpu)")
        $lines.Add("cmo_hyperv_vm_memory_used_bytes{$lbl} $($v.mem_used)")
        if ($v.vhdx_free_bytes -ge 0) {
            $lines.Add("cmo_hyperv_vm_vhdx_free_bytes{$lbl} $($v.vhdx_free_bytes)")
        }
    }
    return ($lines -join "`n") + "`n"
}

function Write-AtomicText {
    param([string]$Path, [string]$Content)
    $dir = Split-Path -Parent $Path
    if ($dir -and -not (Test-Path $dir)) { New-Item -ItemType Directory -Path $dir -Force | Out-Null }
    $tmp = "$Path.tmp.$PID"
    [System.IO.File]::WriteAllText($tmp, $Content, [System.Text.UTF8Encoding]::new($false))
    Move-Item -Path $tmp -Destination $Path -Force
}

if ($ServePort -gt 0) {
    $expectedToken = [System.Environment]::GetEnvironmentVariable($BearerTokenEnv)
    if ([string]::IsNullOrWhiteSpace($expectedToken)) {
        throw "Set environment variable $BearerTokenEnv before starting -ServePort."
    }
    $listener = [System.Net.HttpListener]::new()
    $listener.Prefixes.Add("http://127.0.0.1:$ServePort/")
    $listener.Start()
    Write-Host "Cache Me Outside Hyper-V monitor listening on http://127.0.0.1:$ServePort/ (read-only)"
    try {
        while ($listener.IsListening) {
            $ctx = $listener.GetContext()
            $req = $ctx.Request
            $res = $ctx.Response
            try {
                if ($req.HttpMethod -ne "GET") {
                    $res.StatusCode = 405
                    $res.Close()
                    continue
                }
                if ($req.Url.AbsolutePath -eq "/healthz") {
                    $bytes = [System.Text.Encoding]::UTF8.GetBytes('{"status":"ok"}')
                    $res.ContentType = "application/json"
                    $res.StatusCode = 200
                    $res.OutputStream.Write($bytes, 0, $bytes.Length)
                    $res.Close()
                    continue
                }
                $auth = $req.Headers["Authorization"]
                if ($auth -ne "Bearer $expectedToken") {
                    $res.StatusCode = 401
                    $res.Close()
                    continue
                }
                $snap = Get-HyperVSnapshot
                if ($req.Url.AbsolutePath -eq "/api/v1/snapshot") {
                    $body = ($snap | ConvertTo-Json -Depth 6 -Compress)
                    $res.ContentType = "application/json"
                } elseif ($req.Url.AbsolutePath -eq "/metrics") {
                    $body = Format-PrometheusMetrics -Snap $snap
                    $res.ContentType = "text/plain; version=0.0.4; charset=utf-8"
                } else {
                    $res.StatusCode = 404
                    $res.Close()
                    continue
                }
                $bytes = [System.Text.Encoding]::UTF8.GetBytes($body)
                $res.StatusCode = 200
                $res.OutputStream.Write($bytes, 0, $bytes.Length)
            } finally {
                $res.Close()
            }
        }
    } finally {
        $listener.Stop()
    }
    exit 0
}

$snapshot = Get-HyperVSnapshot
if ($PrometheusTextfile) {
    Write-AtomicText -Path $PrometheusTextfile -Content (Format-PrometheusMetrics -Snap $snapshot)
}
if ($JsonOut) {
    Write-AtomicText -Path $JsonOut -Content ($snapshot | ConvertTo-Json -Depth 6)
}
if (-not $PrometheusTextfile -and -not $JsonOut) {
    $snapshot | ConvertTo-Json -Depth 6
}
