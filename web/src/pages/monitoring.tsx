import { useEffect, useState } from "react";
import { api } from "../api";
import { Notice, Stat, errText } from "../components/ui";
import { Link } from "../router";
import { HypervisorIntegrations } from "./hypervisors";

type Sample = { t: number; ops_per_sec: number; used_memory_bytes: number; hit_ratio: number; connected_clients: number; latency_ms: number };
type Row = { id: string; name: string; status: string; health: string; source: string; encryption: string; tls: boolean; max_memory_bytes: number; used_memory_bytes: number; keys: number; ops_per_sec: number; hit_ratio: number; connected_clients: number; latency_ms: number; reachable: boolean; disk_free_bytes?: number; disk_total_bytes?: number; persist_bytes?: number; persist_max_bytes?: number; disk_guard_active?: boolean; disk_guard_reason?: string; info?: Record<string, string>; slowlog: { id: number; at: number; duration_us: number; command: string[] }[]; series: Sample[] };
type Overview = { generated_at: number; totals: { instances: number; running: number; used_memory_bytes: number; max_memory_bytes: number; keys: number; connected_clients: number; ops_per_sec: number }; instances: Row[]; memory_service: { health: string; banks: number; encrypted: boolean }; alerts: { level: string; instance: string; message: string }[]; hosts?: Host[] };
type HostDisk = { path: string; total_bytes: number; free_bytes: number; used_pct: number };
type Host = { name: string; healthy: boolean; settling: boolean; last_stun_ms?: number; disk?: HostDisk; platform?: { hypervisor: string; container: string; privileged?: boolean; cpus: number; clock_source?: string; balloon?: string; memory: { effective_bytes: number; source: string; lxcfs: boolean }; guest_agent: { name?: string; installed: boolean }; advice: string[] } };
const HV: Record<string, string> = { kvm: "KVM/QEMU", proxmox: "Proxmox VE", vmware: "VMware vSphere/ESXi", hyperv: "Microsoft Hyper-V", xen: "Xen/XCP-ng", "nutanix-ahv": "Nutanix AHV", aws: "AWS (Nitro)", azure: "Microsoft Azure", gcp: "Google Cloud", virtualbox: "VirtualBox", none: "Bare metal", unknown: "Unknown hypervisor" };

/** Hosts behind the user's instances: hypervisor, container, memory and tuning advice from cmo-agent. */
export function Hosts({ hosts }: { hosts: Host[] }) {
  return (
    <section className="surface stack" aria-labelledby="hosts-h">
      <h2 id="hosts-h">Hosts and hypervisors</h2>
      <ul className="list">
        {hosts.map((h) => { const p = h.platform; return (
          <li key={h.name} className="stack">
            <span className="row row--between"><span><strong>{h.name}</strong> · {p ? HV[p.hypervisor] ?? p.hypervisor : "not reported"}{p && p.container !== "none" ? " · " + p.container.toUpperCase() + (p.privileged === undefined ? "" : p.privileged ? " (privileged)" : " (unprivileged)") : ""}</span>
              <span className={"pill pill--" + (h.settling ? "pending" : h.healthy ? "running" : "stopped")}>{h.settling ? "migrating" : h.healthy ? "healthy" : "unhealthy"}</span></span>
            {p && <span className="fine">{mb(p.memory.effective_bytes)} usable ({p.memory.source}{p.memory.lxcfs ? ", lxcfs" : ""}) · {p.cpus} vCPU{p.clock_source ? " · clock " + p.clock_source : ""}{p.balloon ? " · balloon " + p.balloon : ""}{p.guest_agent.name ? " · " + p.guest_agent.name + (p.guest_agent.installed ? " installed" : " missing") : ""}{h.last_stun_ms ? " · last stun " + (h.last_stun_ms / 1000).toFixed(1) + " s" : ""}</span>}
            {h.disk && h.disk.total_bytes > 0 && <span className="fine">Disk headroom: {mb(h.disk.free_bytes)} free / {mb(h.disk.total_bytes)} ({h.disk.used_pct.toFixed(1)}% used) on {h.disk.path}</span>}
            {p && p.advice.length > 0 && <ul className="fine">{p.advice.map((a, k) => <li key={k}>{a}</li>)}</ul>}
          </li>); })}
        {hosts.length === 0 && <li className="empty">No host has reported yet. Hosts appear once cmo-agent on a node reports an instance of yours.</li>}
      </ul>
    </section>
  );
}

const mb = (b: number) => (b / 1048576).toFixed(b < 10485760 ? 1 : 0) + " MB";
const tone = (h: string) => (h === "healthy" ? "running" : h === "stopped" ? "stopped" : "pending");

/** A small interactive SVG line chart with a hover readout. */
export function Chart({ title, data, fmt }: { title: string; data: { t: number; v: number }[]; fmt: (v: number) => string }) {
  const [hover, setHover] = useState<number | null>(null);
  const W = 520, H = 140, P = 6;
  const max = Math.max(1e-9, ...data.map((d) => d.v)) * 1.15;
  const x = (i: number) => P + (data.length < 2 ? (W - 2 * P) / 2 : (i * (W - 2 * P)) / (data.length - 1));
  const y = (v: number) => H - P - (v / max) * (H - 2 * P);
  const line = data.map((d, i) => (i ? "L" : "M") + x(i).toFixed(1) + " " + y(d.v).toFixed(1)).join(" ");
  const h = hover != null ? data[hover] : data[data.length - 1];
  return (
    <figure className="chart surface">
      <figcaption className="row row--between"><span>{title}</span><strong>{h ? fmt(h.v) : "…"}</strong></figcaption>
      <svg viewBox={"0 0 " + W + " " + H} role="img" aria-label={title} preserveAspectRatio="none"
        onMouseMove={(e) => { const r = (e.currentTarget as SVGSVGElement).getBoundingClientRect(); const i = Math.round(((e.clientX - r.left) / r.width) * (data.length - 1)); setHover(Math.max(0, Math.min(data.length - 1, i))); }}
        onMouseLeave={() => setHover(null)}>
        {[0.25, 0.5, 0.75].map((g) => <line key={g} x1={P} x2={W - P} y1={H * g} y2={H * g} className="chart__grid" />)}
        {data.length > 1 && <path d={line + " L" + x(data.length - 1) + " " + (H - P) + " L" + x(0) + " " + (H - P) + " Z"} className="chart__area" />}
        <path d={line} className="chart__line" />
        {hover != null && data[hover] && <><line x1={x(hover)} x2={x(hover)} y1={P} y2={H - P} className="chart__cursor" /><circle cx={x(hover)} cy={y(data[hover].v)} r={4} className="chart__dot" /></>}
        {data.length === 1 && <circle cx={x(0)} cy={y(data[0].v)} r={4} className="chart__dot" />}
      </svg>
      <p className="fine">{h ? new Date(h.t * 1000).toLocaleTimeString() : ""} · {data.length} {data.length === 1 ? "sample" : "samples"}</p>
    </figure>
  );
}

export function Monitoring() {
  const [data, setData] = useState<Overview | null>(null);
  const [err, setErr] = useState("");
  const [every, setEvery] = useState(15);
  const [sel, setSel] = useState("");
  const [creds, setCreds] = useState({ user: "default", password: "" });
  const [n, setN] = useState(0);
  const current = sel || data?.instances[0]?.id || "";
  useEffect(() => {
    let live = true;
    const h: Record<string, string> = {};
    if (creds.user) h["X-Instance-User"] = creds.user;
    if (creds.password) h["X-Instance-Password"] = creds.password;
    const q = current ? "?instance=" + current : "";
    api<Overview>("GET", "/api/monitoring/overview" + q, undefined, h).then((d) => { if (live) { setData(d); setErr(""); } }).catch((x) => live && setErr(errText(x)));
    return () => { live = false; };
  }, [n, current]); // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { if (!every) return; const t = setInterval(() => setN((x) => x + 1), every * 1000); return () => clearInterval(t); }, [every]);
  async function exportGrafana() {
    try {
      const d = await api("GET", "/api/monitoring/grafana-dashboard");
      const url = URL.createObjectURL(new Blob([JSON.stringify(d, null, 2)], { type: "application/json" }));
      const a = document.createElement("a"); a.href = url; a.download = "cache-me-outside-grafana.json"; a.click(); setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (x) { setErr(errText(x)); }
  }
  const t = data?.totals;
  const row = data?.instances.find((i) => i.id === current);
  const s = row?.series ?? [];
  return (
    <>
      <header className="dash__head">
        <div><h1>Monitoring</h1><p className="muted">Live health and telemetry for your instances and agent memory.</p></div>
        <div className="row">
          <label className="row fine">Refresh <select aria-label="Auto refresh" value={every} onChange={(e) => setEvery(Number(e.target.value))}><option value={5}>5s</option><option value={15}>15s</option><option value={30}>30s</option><option value={0}>Pause</option></select></label>
          <button className="btn" onClick={() => setN((x) => x + 1)}>Refresh</button>
          <button className="btn btn--primary" onClick={exportGrafana}>Export Grafana JSON</button>
        </div>
      </header>
      {err && <Notice kind="error">{err}</Notice>}
      <div className="stats">
        <Stat label="Instances" value={t ? t.running + " / " + t.instances + " running" : "…"} />
        <Stat label="Ops/s" value={t ? t.ops_per_sec.toFixed(1) : "…"} />
        <Stat label="Memory" value={t ? mb(t.used_memory_bytes) + " of " + mb(t.max_memory_bytes) : "…"} />
        <Stat label="Keys" value={t?.keys ?? "…"} />
        <Stat label="Clients" value={t?.connected_clients ?? "…"} />
        <Stat label="Alerts" value={data?.alerts.length ?? "…"} tone={data && data.alerts.length === 0 ? "ok" : data ? "warn" : undefined} />
      </div>
      <section className="surface form">
        <h2>Service health</h2>
        <div className="health-grid">
          {data?.instances.map((i) => (
            <button key={i.id} className={"health" + (i.id === current ? " on" : "")} onClick={() => setSel(i.id)}>
              <span className="row row--between"><strong>{i.name}</strong><span className={"pill pill--" + tone(i.health)}>{i.health}</span></span>
              <span className="fine">{mb(i.used_memory_bytes)} / {mb(i.max_memory_bytes)} · {i.keys} keys · {i.reachable ? i.latency_ms.toFixed(2) + " ms" : "no reply"}</span>
              <span className="fine">TLS {i.tls ? "on" : "off"} · encryption {i.encryption}{i.disk_guard_active ? " · disk guard ACTIVE" : i.disk_total_bytes ? " · disk " + mb(i.disk_free_bytes ?? 0) + " free" : ""}</span>
            </button>))}
          {data && <div className="health"><span className="row row--between"><strong>Agent memory</strong><span className={"pill pill--" + tone(data.memory_service.health)}>{data.memory_service.health}</span></span><span className="fine">{data.memory_service.banks} banks · encryption {data.memory_service.encrypted ? "on" : "off"}</span><Link to="/app/memory" className="fine">Open memory</Link></div>}
          {data?.instances.length === 0 && <p className="empty">No instances yet. <Link to="/app">Create one</Link>.</p>}
        </div>
      </section>
      {row && <>
        <div className="charts">
          <Chart title="Operations per second" data={s.map((x) => ({ t: x.t, v: x.ops_per_sec }))} fmt={(v) => v.toFixed(1)} />
          <Chart title="Memory used" data={s.map((x) => ({ t: x.t, v: x.used_memory_bytes }))} fmt={mb} />
          <Chart title="Hit ratio" data={s.map((x) => ({ t: x.t, v: x.hit_ratio * 100 }))} fmt={(v) => v.toFixed(1) + "%"} />
          <Chart title="Connected clients" data={s.map((x) => ({ t: x.t, v: x.connected_clients }))} fmt={(v) => String(Math.round(v))} />
          <Chart title="Latency" data={s.map((x) => ({ t: x.t, v: x.latency_ms }))} fmt={(v) => v.toFixed(2) + " ms"} />
        </div>
        <div className="cols">
          <section className="surface form">
            <h2>Persistence disk safety · {row.name}</h2>
            <p className="row row--between">
              <span>Guard status</span>
              <span className={"pill pill--" + (row.disk_guard_active ? "stopped" : "running")}>{row.disk_guard_active ? "guarded" : "safe"}</span>
            </p>
            <p className="fine">
              {row.disk_total_bytes
                ? "Disk headroom: " + mb(row.disk_free_bytes ?? 0) + " free of " + mb(row.disk_total_bytes)
                : "Disk headroom: waiting for node agent telemetry."}
              {row.persist_bytes !== undefined && row.persist_bytes > 0
                ? " · Persistence files: " + mb(row.persist_bytes) + (row.persist_max_bytes ? " / " + mb(row.persist_max_bytes) + " cap" : "")
                : ""}
            </p>
            {row.disk_guard_active && row.disk_guard_reason && <Notice kind="error">{row.disk_guard_reason}</Notice>}
          </section>
          <section className="surface form">
            <h2>Slowlog · {row.name}</h2>
            <div className="grid2 creds">
              <label className="field"><span className="field__label">ACL user</span><input value={creds.user} onChange={(e) => setCreds({ ...creds, user: e.target.value })} autoComplete="off" /></label>
              <label className="field"><span className="field__label">Password</span><input type="password" value={creds.password} onChange={(e) => setCreds({ ...creds, password: e.target.value })} autoComplete="off" /></label>
            </div>
            <button className="btn btn--sm" onClick={() => setN((x) => x + 1)}>Read slowlog and INFO</button>
            {row.info && <p className="fine">Version {row.info.engine_version || row.info.cmo_version || "—"} · up {Math.round(Number(row.info.uptime_in_seconds || 0) / 60)} min · evicted {row.info.evicted_keys} · expired {row.info.expired_keys}</p>}
            <ul className="list">
              {row.slowlog.slice(0, 10).map((e) => <li key={e.id}><span><code>{e.command.join(" ").slice(0, 80)}</code></span><span className="muted">{(e.duration_us / 1000).toFixed(2)} ms · {new Date(e.at * 1000).toLocaleTimeString()}</span></li>)}
              {row.slowlog.length === 0 && <li className="empty">{row.info ? "No slow commands logged." : "Enter credentials to read the slowlog."}</li>}
            </ul>
          </section>
          {data && <Hosts hosts={data.hosts ?? []} />}
      <HypervisorIntegrations />
      <section className="surface form">
            <h2>Alerts</h2>
            <ul className="list">
              {data?.alerts.map((a, k) => <li key={k}><span><span className={"pill pill--" + (a.level === "critical" ? "stopped" : "pending")}>{a.level}</span> <strong>{a.instance}</strong> {a.message}</span></li>)}
              {data?.alerts.length === 0 && <li className="empty">All clear. Alerts fire above 80% memory, under 50% hit ratio, over 50 ms latency or on slow commands.</li>}
            </ul>
          </section>
        </div>
      </>}
    </>
  );
}
