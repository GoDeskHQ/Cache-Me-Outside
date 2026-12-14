import { useEffect, useState, type FormEvent } from "react";
import { api } from "../api";
import { Field, Notice, errText, useApi } from "../components/ui";
import { Shredder } from "../components/Shredder";

type Integration = { id: string; kind: string; name: string; base_url: string; user: string; verify_tls: boolean; match_tag: string; last_status: string; last_error: string; last_checked: number; owner_email?: string };
type HVNode = { name: string; status: string; cpu: number; mem_used: number; mem_total: number };
type HVGuest = { id: string; name: string; kind: string; node: string; status: string; mem_total: number; lock?: string; ha_state?: string };
type Result = { id: string; name: string; kind: string; status: string; error?: string; other_guests: number; snapshot?: { nodes: HVNode[]; guests: HVGuest[]; ha?: string; warnings: string[] } };

export const KIND_LABEL: Record<string, string> = { proxmox: "Proxmox VE", vsphere: "VMware vCenter", nutanix: "Nutanix Prism Central", xo: "Xen Orchestra (XCP-ng)" };
const USER_HINT: Record<string, string> = {
  proxmox: "API token id, user@realm!tokenname (a PVEAuditor token is enough)",
  vsphere: "A read-only vCenter user",
  nutanix: "A Prism Central user with the Viewer role",
  xo: "Not used; paste a read-only Xen Orchestra token as the secret",
};
const gb = (b: number) => (b ? (b / 1073741824).toFixed(1) + " GB" : "–");
const tone = (s: string) => (s === "online" || s === "running" || s === "ok" ? "running" : s === "paused" || s === "maintenance" ? "pending" : "stopped");

/** User dashboard: connect read-only hypervisor APIs and see the hosts behind your CMO nodes. */
export function HypervisorIntegrations() {
  const [list, setList] = useState<Integration[]>([]);
  const [secrets, setSecrets] = useState(true);
  const [res, setRes] = useState<Result[]>([]);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const [f, setF] = useState({ kind: "proxmox", name: "", base_url: "", user: "", secret: "", verify_tls: true, match_tag: "cmo" });
  async function load() {
    try {
      const l = await api<{ integrations: Integration[]; secrets_enabled: boolean }>("GET", "/api/monitoring/hypervisors");
      setList(l.integrations); setSecrets(l.secrets_enabled);
      if (l.integrations.length) setRes((await api<{ results: Result[] }>("GET", "/api/monitoring/hypervisors/status")).results);
      else setRes([]);
      setErr("");
    } catch (x) { setErr(errText(x)); }
  }
  useEffect(() => { load(); }, []);
  async function add(e: FormEvent) {
    e.preventDefault(); setBusy(true);
    try { await api("POST", "/api/monitoring/hypervisors", f); setF({ ...f, name: "", base_url: "", user: "", secret: "" }); await load(); }
    catch (x) { setErr(errText(x)); } finally { setBusy(false); }
  }
  return (
    <section className="surface stack" aria-labelledby="hvi-h">
      <h2 id="hvi-h">Hypervisor integrations</h2>
      <p className="muted">Optional. Connect a read-only API account and CMO shows node, VM and container health and the HA state for the guests that run your CMO nodes (tagged <code>{f.match_tag || "cmo"}</code> or named like a node). Secrets are sealed on the server and never shown again.</p>
      {err && <Notice kind="error">{err}</Notice>}
      {!secrets && <Notice kind="info">This server has no CMO_MEMORY_KEY, so it cannot store integration secrets yet.</Notice>}
      {res.map((r) => (
        <div key={r.id} className="stack hv">
          <div className="row row--between"><span><strong>{r.name}</strong> · {KIND_LABEL[r.kind] ?? r.kind}{r.snapshot?.ha ? " · HA " + r.snapshot.ha : ""}</span><span className={"pill pill--" + tone(r.status)}>{r.status === "ok" ? "connected" : "error"}</span></div>
          {r.error && <p className="fine">{r.error}</p>}
          {r.snapshot && <>
            <ul className="list">
              {r.snapshot.nodes.map((n) => <li key={n.name}><span>Host <strong>{n.name}</strong>{n.mem_total ? " · " + gb(n.mem_used) + " / " + gb(n.mem_total) : ""}{n.cpu ? " · CPU " + Math.round(n.cpu * 100) + "%" : ""}</span><span className={"pill pill--" + tone(n.status)}>{n.status}</span></li>)}
              {r.snapshot.guests.map((g) => <li key={g.id}><span>{g.kind === "lxc" ? "LXC" : "VM"} <strong>{g.name}</strong> on {g.node || "?"}{g.ha_state ? " · HA " + g.ha_state : ""}{g.lock ? " · " + g.lock : ""}</span><span className={"pill pill--" + tone(g.status)}>{g.status}</span></li>)}
              {r.snapshot.guests.length === 0 && <li className="empty">No guest is tagged {list.find((i) => i.id === r.id)?.match_tag ?? "cmo"} or named like a CMO node yet.</li>}
            </ul>
            <p className="fine">{r.other_guests} other {r.other_guests === 1 ? "guest is" : "guests are"} not a CMO host and {r.other_guests === 1 ? "is" : "are"} not listed.</p>
            {r.snapshot.warnings.length > 0 && <ul className="fine">{r.snapshot.warnings.map((w, k) => <li key={k}>{w}</li>)}</ul>}
          </>}
          <Shredder itemName={r.name} onDelete={async () => { try { await api("DELETE", "/api/monitoring/hypervisors/" + r.id); return { ok: true, soft: false }; } catch (x) { return { ok: false, error: errText(x) }; } }} onSettled={load} />
        </div>
      ))}
      <form className="form hv__form" onSubmit={add}>
        <Field label="Type"><select value={f.kind} onChange={(e) => setF({ ...f, kind: e.target.value })}>{Object.entries(KIND_LABEL).map(([k, v]) => <option key={k} value={k}>{v}</option>)}</select></Field>
        <Field label="Name"><input value={f.name} onChange={(e) => setF({ ...f, name: e.target.value })} required maxLength={64} /></Field>
        <Field label="API URL" hint="https only, for example the cluster's web address"><input type="url" value={f.base_url} onChange={(e) => setF({ ...f, base_url: e.target.value })} required /></Field>
        <Field label="User or token id" hint={USER_HINT[f.kind]}><input value={f.user} onChange={(e) => setF({ ...f, user: e.target.value })} required={f.kind !== "xo"} autoComplete="off" /></Field>
        <Field label="Secret" hint="Token secret or password"><input type="password" value={f.secret} onChange={(e) => setF({ ...f, secret: e.target.value })} required autoComplete="new-password" /></Field>
        <Field label="CMO tag"><input value={f.match_tag} onChange={(e) => setF({ ...f, match_tag: e.target.value })} maxLength={64} /></Field>
        <label className="check"><input type="checkbox" checked={f.verify_tls} onChange={(e) => setF({ ...f, verify_tls: e.target.checked })} /> Verify the TLS certificate</label>
        <button className="btn btn--primary" disabled={busy || !secrets}>Connect</button>
      </form>
    </section>
  );
}

/** Admin host ops: every integration's health and each node's platform. */
export function AdminHypervisors() {
  const { data, error } = useApi<any>("/api/admin/hypervisors");
  return (
    <section className="surface form"><h2>Hypervisor integrations</h2>
      {error && <Notice kind="error">{error}</Notice>}
      {data && <>
        <p className="muted">{data.integrations.length} {data.integrations.length === 1 ? "integration" : "integrations"}, {data.failing} failing · private addresses {data.allow_private ? "allowed" : "blocked"} · secrets {data.secrets_enabled ? "enabled" : "disabled (no CMO_MEMORY_KEY)"}</p>
        <ul className="list">{data.integrations.map((h: Integration) => <li key={h.id}><span><strong>{h.name}</strong> · {KIND_LABEL[h.kind] ?? h.kind} · {h.owner_email}{h.last_error ? " · " + h.last_error : ""}</span><span className={"pill pill--" + (h.last_status === "ok" ? "running" : h.last_status ? "stopped" : "pending")}>{h.last_status || "unchecked"}</span></li>)}
          {data.integrations.length === 0 && <li className="empty">No user has connected a hypervisor API yet.</li>}</ul>
      </>}
    </section>
  );
}
