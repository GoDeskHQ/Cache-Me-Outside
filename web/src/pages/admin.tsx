import { useEffect, useMemo, useState, type FormEvent } from "react";
import { api, date, type Coupon, type Lead } from "../api";
import { Field, Notice, Stat, errText, useApi } from "../components/ui";
import { Shredder } from "../components/Shredder";
import { AdminHypervisors } from "./hypervisors";

const iso = (d: Date) => d.toISOString().slice(0, 10);
const VIEWPORTS: [string, number][] = [["All viewports", 0], ["Mobile", 360], ["Tablet", 768], ["Desktop", 1440], ["Wide", 1920]];
const ROUTES = ["/", "/pricing", "/contact", "/privacy", "/terms", "/security"];

type Heat = { path: string; grid: number; pageviews: number; clicks: number; cells: { col: number; row: number; count: number }[]; routes: { path: string; pageviews: number }[] };

/** Opacity 0.08–0.85 relative to the busiest cell. */
export const heatAlpha = (count: number, max: number) => (max <= 0 ? 0 : 0.08 + 0.77 * (count / max));

export function Heatmap() {
  const today = new Date();
  const [q, setQ] = useState({ path: "/", vw: 0, from: iso(new Date(today.getTime() - 29 * 864e5)), to: iso(today) });
  const qs = "/api/admin/heatmap?" + new URLSearchParams({ path: q.path, vw: String(q.vw), from: q.from, to: q.to, grid: "24" });
  const { data, error } = useApi<Heat>(qs);
  const max = useMemo(() => Math.max(0, ...(data?.cells.map((c) => c.count) ?? [0])), [data]);
  const aspect = q.vw === 360 ? "9 / 19" : q.vw === 768 ? "3 / 4" : "16 / 10";
  return (
    <>
      <header className="dash__head"><div><h1>Visitor heatmap</h1><p className="muted">Clicks on public pages, without cookies or IP addresses. DNT and GPC visitors are never recorded.</p></div></header>
      <div className="filters surface">
        <Field label="Route"><select value={q.path} onChange={(e) => setQ({ ...q, path: e.target.value })}>{Array.from(new Set([...ROUTES, ...(data?.routes.map((r) => r.path) ?? [])])).map((r) => <option key={r}>{r}</option>)}</select></Field>
        <Field label="Viewport"><select value={q.vw} onChange={(e) => setQ({ ...q, vw: Number(e.target.value) })}>{VIEWPORTS.map(([l, v]) => <option key={v} value={v}>{l}</option>)}</select></Field>
        <Field label="From"><input type="date" value={q.from} max={q.to} onChange={(e) => setQ({ ...q, from: e.target.value })} /></Field>
        <Field label="To"><input type="date" value={q.to} min={q.from} onChange={(e) => setQ({ ...q, to: e.target.value })} /></Field>
      </div>
      {error && <Notice kind="error">{error}</Notice>}
      <div className="cols cols--wide">
        <figure className="heat surface" style={{ aspectRatio: aspect }} aria-label={"Click heatmap for " + q.path}>
          <div className="heat__page" aria-hidden="true"><i /><i /><i /><i /></div>
          {data?.cells.map((c) => (
            <span key={c.col + "-" + c.row} className="heat__cell" title={c.count + " clicks"}
              style={{ left: (c.col / data.grid) * 100 + "%", top: (c.row / data.grid) * 100 + "%", width: 100 / data.grid + "%", height: 100 / data.grid + "%", opacity: heatAlpha(c.count, max) }} />
          ))}
          {data && data.clicks === 0 && <figcaption className="empty">No clicks recorded for this filter yet.</figcaption>}
        </figure>
        <aside className="stack">
          <Stat label="Page views" value={data?.pageviews ?? "…"} />
          <Stat label="Clicks" value={data?.clicks ?? "…"} />
          <div className="surface form"><h3>Top routes</h3><ul className="list">{data?.routes.map((r) => <li key={r.path}><button className="link" onClick={() => setQ({ ...q, path: r.path })}>{r.path}</button><span>{r.pageviews}</span></li>)}</ul></div>
        </aside>
      </div>
    </>
  );
}

const STATUSES = ["new", "contacted", "qualified", "won", "lost"];

export function CRM() {
  const [status, setStatus] = useState("");
  const { data, error, reload } = useApi<{ leads: Lead[] }>("/api/admin/crm/leads" + (status ? "?status=" + status : ""));
  const [open, setOpen] = useState<string | null>(null);
  const detail = useApi<Lead>(open ? "/api/admin/crm/leads/" + open : null);
  const [note, setNote] = useState("");
  const [err, setErr] = useState("");
  const counts = useMemo(() => STATUSES.map((s) => [s, data?.leads.filter((l) => l.status === s).length ?? 0] as const), [data]);
  async function patch(id: string, body: object) {
    setErr("");
    try { const l = await api<Lead>("PATCH", "/api/admin/crm/leads/" + id, body); if (open === id) detail.setData(l); reload(); }
    catch (x) { setErr(errText(x)); }
  }
  return (
    <>
      <header className="dash__head"><div><h1>Leads</h1><p className="muted">Every contact-form message lands here.</p></div></header>
      <nav className="pipeline" aria-label="Filter by status">
        <button className={status === "" ? "on" : ""} onClick={() => setStatus("")}>All</button>
        {counts.map(([s, n]) => <button key={s} className={status === s ? "on" : ""} onClick={() => setStatus(s)}>{s} {!status && <em>{n}</em>}</button>)}
      </nav>
      {(error || err) && <Notice kind="error">{error || err}</Notice>}
      <div className="table surface" role="table" aria-label="Leads">
        <div className="tr th tr--crm" role="row"><span>Name</span><span>Email</span><span>Status</span><span>Received</span><span /></div>
        {data?.leads.length === 0 && <p className="empty">No leads in this view.</p>}
        {data?.leads.map((l) => (
          <div key={l.id} className="tr tr--crm" role="row">
            <span><button className="link" onClick={() => setOpen(open === l.id ? null : l.id)} aria-expanded={open === l.id}>{l.name}</button>{l.company && <small className="muted"> · {l.company}</small>}</span>
            <span>{l.email}</span>
            <span><select aria-label={"Status for " + l.name} value={l.status} onChange={(e) => patch(l.id, { status: e.target.value })}>{STATUSES.map((s) => <option key={s}>{s}</option>)}</select></span>
            <span>{date(l.created_at)}</span>
            <span><Shredder itemName={l.name}
              onDelete={async () => { try { await api("DELETE", "/api/admin/crm/leads/" + l.id); return { ok: true, soft: true, undoUntil: Date.now() + 8000 }; } catch (x) { return { ok: false, error: errText(x) }; } }}
              onUndo={async () => { try { await api("POST", "/api/admin/crm/leads/" + l.id + "/restore"); reload(); return true; } catch { return false; } }}
              onSettled={reload} /></span>
            {open === l.id && detail.data && (
              <div className="lead">
                <p className="lead__msg">{detail.data.message}</p>
                <p className="fine">{detail.data.sms_consent ? "Agreed to text messages." : "No text-message consent."}</p>
                <ul className="notes">{detail.data.notes?.map((n) => <li key={n.id}><span className="muted">{date(n.created_at)}</span> {n.body}</li>)}</ul>
                <form className="row" onSubmit={(e: FormEvent) => { e.preventDefault(); if (note.trim()) { void patch(l.id, { note: note.trim() }); setNote(""); } }}>
                  <input aria-label="Add a note" placeholder="Add a note" value={note} onChange={(e) => setNote(e.target.value)} maxLength={5000} />
                  <button className="btn">Add note</button>
                </form>
              </div>
            )}
          </div>
        ))}
      </div>
    </>
  );
}

export function Coupons() {
  const { data, error, reload } = useApi<{ coupons: Coupon[] }>("/api/admin/coupons");
  const [f, setF] = useState({ code: "", percent_off: 20, max_uses: "" });
  const [err, setErr] = useState("");
  const act = async (fn: () => Promise<unknown>) => { setErr(""); try { await fn(); reload(); } catch (x) { setErr(errText(x)); } };
  return (
    <>
      <header className="dash__head"><div><h1>Coupon codes</h1><p className="muted">A 100% code activates the plan without a card prompt. GodMode is built in and can be edited or turned off, not deleted.</p></div></header>
      {(error || err) && <Notice kind="error">{error || err}</Notice>}
      <div className="table surface" role="table" aria-label="Coupons">
        <div className="tr th tr--cp" role="row"><span>Code</span><span>Percent off</span><span>Uses</span><span>Max uses</span><span>Enabled</span><span /></div>
        {data?.coupons.map((c) => <CouponRow key={c.code} c={c} act={act} />)}
      </div>
      <form className="surface form inline-form" onSubmit={(e) => { e.preventDefault(); act(async () => { await api("POST", "/api/admin/coupons", { code: f.code.trim(), percent_off: f.percent_off, ...(f.max_uses ? { max_uses: Number(f.max_uses) } : {}) }); setF({ code: "", percent_off: 20, max_uses: "" }); }); }}>
        <h2>Add a code</h2>
        <div className="grid4">
          <Field label="Code"><input required pattern="[A-Za-z0-9_\-]{3,32}" value={f.code} onChange={(e) => setF({ ...f, code: e.target.value })} /></Field>
          <Field label="Percent off"><input type="number" min={1} max={100} required value={f.percent_off} onChange={(e) => setF({ ...f, percent_off: Number(e.target.value) })} /></Field>
          <Field label="Max uses" hint="Blank for unlimited."><input type="number" min={0} value={f.max_uses} onChange={(e) => setF({ ...f, max_uses: e.target.value })} /></Field>
        </div>
        <button className="btn btn--primary">Add code</button>
      </form>
    </>
  );
}

function CouponRow({ c, act }: { c: Coupon; act: (fn: () => Promise<unknown>) => Promise<void> }) {
  const [pct, setPct] = useState(c.percent_off);
  const [max, setMax] = useState(c.max_uses == null ? "" : String(c.max_uses));
  const dirty = pct !== c.percent_off || max !== (c.max_uses == null ? "" : String(c.max_uses));
  const url = "/api/admin/coupons/" + encodeURIComponent(c.code);
  return (
    <div className="tr tr--cp" role="row">
      <span><code>{c.code}</code>{c.builtin && <small className="pill">built-in</small>}</span>
      <span><input aria-label={"Percent off for " + c.code} type="number" min={1} max={100} value={pct} onChange={(e) => setPct(Number(e.target.value))} /></span>
      <span>{c.uses}</span>
      <span><input aria-label={"Max uses for " + c.code} type="number" min={0} placeholder="∞" value={max} onChange={(e) => setMax(e.target.value)} /></span>
      <span><label className="switch"><input type="checkbox" role="switch" checked={c.enabled} onChange={(e) => act(() => api("PATCH", url, { enabled: e.target.checked }))} /><span className="sr-only">Enabled</span></label></span>
      <span className="row">
        {dirty && <button className="btn btn--sm" onClick={() => act(() => api("PATCH", url, max === "" ? { percent_off: pct, clear_max_uses: true } : { percent_off: pct, max_uses: Number(max) }))}>Save</button>}
        {!c.builtin && <Shredder itemName={c.code} onDelete={async () => { try { await api("DELETE", url); return { ok: true, soft: false }; } catch (x) { return { ok: false, error: errText(x) }; } }} onSettled={() => act(async () => {})} />}
      </span>
    </div>
  );
}

export function Ops() {
  const { data, error } = useApi<any>("/api/admin/ops");
  return (
    <>
      <header className="dash__head"><div><h1>Platform</h1><p className="muted">Instance inventory, node health and release status.</p></div></header>
      {error && <Notice kind="error">{error}</Notice>}
      {data && <>
        <div className="stats">
          <Stat label="Instances" value={data.instances.total} />
          <Stat label="Running" value={data.instances.by_status.running ?? 0} tone="ok" />
          <Stat label="Stopped" value={data.instances.by_status.stopped ?? 0} />
          <Stat label="Nodes healthy" value={data.nodes.healthy + " / " + data.nodes.total} tone={data.nodes.healthy === data.nodes.total ? "ok" : "warn"} />
          <Stat label="Users" value={data.users} />
          <Stat label="Schema" value={"v" + data.schema_version} />
        </div>
        <div className="cols">
          <section className="surface form"><h2>Nodes</h2>
            <ul className="list">{data.nodes.list.map((n: any) => <li key={n.name}><span><strong>{n.name}</strong> · {n.version}{n.platform ? " · " + n.platform.hypervisor + (n.platform.container !== "none" ? "/" + n.platform.container : "") + " · " + Math.round(n.platform.memory.effective_bytes / 1048576) + " MB usable" + (n.platform.advice.length ? " · " + n.platform.advice.length + " tuning notes" : "") : ""}{n.settling ? " · settling after migration" : ""}</span><span className={"pill pill--" + (n.healthy && !n.stale ? "running" : "stopped")}>{n.stale ? "stale" : n.healthy ? "healthy" : "unhealthy"}</span></li>)}
              {data.nodes.list.length === 0 && <li className="empty">No node has reported in yet.</li>}</ul>
          </section>
          <section className="surface form"><h2>Updates</h2>
            <ul className="list">
              <li><span>Self-updater</span><span className={"pill pill--" + (data.updater.self_update_enabled ? "running" : "stopped")}>{data.updater.self_update_enabled ? "on" : "off"}</span></li>
              <li><span>Channel</span><code>{data.updater.channel || "stable"}</code></li>
              <li><span>Current release</span><code>{data.updater.current_release || "dev"}</code></li>
              <li><span>Encryption provider</span><code>{data.encryption_provider}</code></li>
            </ul>
          </section>
        </div>
        <AdminHypervisors />
        <SystemMetrics />
        <UsersList />
      </>}
    </>
  );
}

export type AuditEntry = { id: string; at: number; actor_email?: string; action: string; target?: string; result: string; ip?: string; detail?: string };
const AUDIT_GROUPS: [string, string][] = [["", "All"], ["auth.", "Sign-in"], ["instance.", "Instances"], ["admin.", "Admin"], ["billing.", "Billing"], ["account.", "Account"]];
const PAGE = 50;

/** Merges a page of older entries, dropping any already shown. */
export function mergeAudit(shown: AuditEntry[], page: AuditEntry[]) {
  const seen = new Set(shown.map((e) => e.id));
  return shown.concat(page.filter((e) => !seen.has(e.id)));
}

export function auditQuery(action: string, actor: string, before?: number) {
  const q = new URLSearchParams({ limit: String(PAGE) });
  if (action) q.set("action", action);
  if (actor.trim()) q.set("actor", actor.trim());
  if (before) q.set("before", String(before));
  return "/api/admin/audit?" + q.toString();
}

const when = (t: number) => new Date(t * 1000).toISOString().replace("T", " ").slice(0, 19) + " UTC";

export function Audit() {
  const [action, setAction] = useState("");
  const [actorInput, setActorInput] = useState("");
  const [actor, setActor] = useState("");
  const [rows, setRows] = useState<AuditEntry[]>([]);
  const [more, setMore] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  async function load(reset: boolean) {
    setBusy(true); setErr("");
    try {
      const before = reset || rows.length === 0 ? undefined : rows[rows.length - 1].at;
      const r = await api<{ entries: AuditEntry[] }>("GET", auditQuery(action, actor, before));
      // "before" is inclusive (same-second entries), so drop repeats and stop
      // when a full page brings nothing new.
      const next = reset ? r.entries : mergeAudit(rows, r.entries);
      setMore(r.entries.length === PAGE && next.length > (reset ? 0 : rows.length));
      setRows(next);
    } catch (x) { setErr(errText(x)); } finally { setBusy(false); }
  }
  useEffect(() => { void load(true); }, [action, actor]); // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <>
      <header className="dash__head"><div><h1>Audit log</h1><p className="muted">Sign-ins, instance changes and admin actions, newest first. Secrets are never recorded.</p></div></header>
      <div className="toolbar">
        <nav className="pipeline" aria-label="Filter by action">
          {AUDIT_GROUPS.map(([p, label]) => <button key={label} className={action === p ? "on" : ""} onClick={() => setAction(p)}>{label}</button>)}
        </nav>
        <form className="row" role="search" onSubmit={(e: FormEvent) => { e.preventDefault(); setActor(actorInput); }}>
          <input type="email" aria-label="Filter by actor email" placeholder="actor email" value={actorInput} onChange={(e) => setActorInput(e.target.value)} />
          <button className="btn">Filter</button>
          {actor && <button type="button" className="link" onClick={() => { setActor(""); setActorInput(""); }}>Clear</button>}
        </form>
      </div>
      {err && <Notice kind="error">{err}</Notice>}
      <div className="table surface" role="table" aria-label="Audit log">
        <div className="tr th tr--audit" role="row"><span>When</span><span>Action</span><span>Actor</span><span>Target</span><span>Result</span></div>
        {!busy && rows.length === 0 && <p className="empty">No audit entries match this view.</p>}
        {rows.map((e) => (
          <div key={e.id} className="tr tr--audit" role="row">
            <span className="mono">{when(e.at)}</span>
            <span><code>{e.action}</code></span>
            <span>{e.actor_email || <span className="muted">system</span>}{e.ip && <small className="muted"> · {e.ip}</small>}</span>
            <span className="mono clip" title={e.detail || e.target}>{e.target || "—"}</span>
            <span><span className={"pill pill--" + (e.result === "ok" ? "running" : "stopped")}>{e.result}</span></span>
          </div>
        ))}
      </div>
      <div className="row row--center">
        {more && <button className="btn" disabled={busy} onClick={() => load(false)}>{busy ? "Loading…" : "Load older"}</button>}
        {!more && rows.length > 0 && <span className="fine">End of log for this view.</span>}
      </div>
    </>
  );
}

type Summary = { version: string; uptime_seconds: number; users: number; admins: number; instances: Record<string, number>; instances_reporting: number; audit_log_entries: number; requests_total: number; client_errors: number; server_errors: number; top_routes: { route: string; count: number; avg_ms: number }[] };

export function uptime(s: number) {
  const d = Math.floor(s / 86400), h = Math.floor((s % 86400) / 3600), m = Math.floor((s % 3600) / 60);
  return d ? d + "d " + h + "h" : h ? h + "h " + m + "m" : m + "m";
}

function SystemMetrics() {
  const { data, error, reload } = useApi<Summary>("/api/admin/metrics/summary");
  useEffect(() => { const t = setInterval(reload, 30000); return () => clearInterval(t); }, []); // eslint-disable-line react-hooks/exhaustive-deps
  if (error) return <Notice kind="error">{error}</Notice>;
  if (!data) return <p className="muted">Loading metrics…</p>;
  const errRate = data.requests_total ? (data.server_errors / data.requests_total) * 100 : 0;
  return (
    <section className="surface form">
      <div className="row row--between"><h2>System metrics</h2><span className="fine">Refreshes every 30s · Prometheus text at <code>/api/admin/metrics</code></span></div>
      <div className="stats">
        <Stat label="Uptime" value={uptime(data.uptime_seconds)} />
        <Stat label="Requests" value={data.requests_total.toLocaleString("en-US")} />
        <Stat label="5xx rate" value={errRate.toFixed(2) + "%"} tone={errRate < 1 ? "ok" : "warn"} />
        <Stat label="4xx" value={data.client_errors.toLocaleString("en-US")} />
        <Stat label="Reporting instances" value={data.instances_reporting} />
        <Stat label="Audit entries" value={data.audit_log_entries.toLocaleString("en-US")} />
      </div>
      <ul className="list">
        {data.top_routes.map((r) => <li key={r.route}><code>{r.route}</code><span>{r.count.toLocaleString("en-US")} req · {r.avg_ms.toFixed(1)} ms avg</span></li>)}
        {data.top_routes.length === 0 && <li className="empty">No requests recorded since start.</li>}
      </ul>
    </section>
  );
}

type AdminUser = { id: string; email: string; role: string; email_verified: boolean; two_factor_enabled: boolean; disabled: boolean; created_at: number };

function UsersList() {
  const { data, error } = useApi<{ users: AdminUser[] }>("/api/admin/users");
  const [q, setQ] = useState("");
  const rows = (data?.users ?? []).filter((u) => !q || u.email.includes(q.toLowerCase()));
  return (
    <section className="surface form">
      <div className="row row--between"><h2>Users</h2><input aria-label="Filter users by email" placeholder="filter by email" value={q} onChange={(e) => setQ(e.target.value)} /></div>
      {error && <Notice kind="error">{error}</Notice>}
      <div className="table" role="table" aria-label="Users">
        <div className="tr th" role="row"><span>Email</span><span>Role</span><span>Verified</span><span>2FA</span><span>Status</span><span>Joined</span></div>
        {rows.map((u) => (
          <div className="tr" role="row" key={u.id}>
            <span>{u.email}</span><span>{u.role}</span><span>{u.email_verified ? "yes" : "no"}</span><span>{u.two_factor_enabled ? "on" : "off"}</span>
            <span><span className={"pill pill--" + (u.disabled ? "stopped" : "running")}>{u.disabled ? "disabled" : "active"}</span></span><span>{date(u.created_at)}</span>
          </div>))}
        {data && rows.length === 0 && <p className="empty">No users match.</p>}
      </div>
    </section>
  );
}
