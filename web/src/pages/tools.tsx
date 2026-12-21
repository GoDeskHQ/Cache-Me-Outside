import { useState, type FormEvent } from "react";
import { api } from "../api";
import { Field, Notice, errText } from "../components/ui";
import { Shredder } from "../components/Shredder";

/** ACL credentials for data-plane calls. Held in memory only, sent per request as headers, never stored. */
export type Creds = { user: string; password: string };
export const credHeaders = (c: Creds): Record<string, string> => {
  const h: Record<string, string> = {};
  if (c.user) h["X-Instance-User"] = c.user;
  if (c.password) h["X-Instance-Password"] = c.password;
  return h;
};

type KeyRow = { key: string; type: string; ttl_ms: number };
type Check = { name: string; ok: boolean; detail?: string };

const ttlText = (ms: number) => (ms < 0 ? "no expiry" : ms < 60000 ? Math.round(ms / 1000) + "s" : ms < 3600000 ? Math.round(ms / 60000) + "m" : Math.round(ms / 3600000) + "h");

export function InstanceTools({ base, users }: { base: string; users: string[] }) {
  const [tab, setTab] = useState<"data" | "migrate" | "compat">("data");
  const [creds, setCreds] = useState<Creds>({ user: users[0] ?? "default", password: "" });
  return (
    <section className="surface form tools">
      <div className="row row--between">
        <h2>Data tools</h2>
        <nav className="pipeline tabs" role="tablist" aria-label="Data tools">
          {([["data", "Data explorer"], ["migrate", "Live migration"], ["compat", "Compatibility"]] as const).map(([k, t]) =>
            <button key={k} role="tab" aria-selected={tab === k} className={tab === k ? "on" : ""} onClick={() => setTab(k)}>{t}</button>)}
        </nav>
      </div>
      <div className="grid2 creds" aria-label="Instance credentials">
        <Field label="ACL user"><input value={creds.user} list="acl-users" onChange={(e) => setCreds({ ...creds, user: e.target.value })} autoComplete="off" /></Field>
        <Field label="Password" hint="Used for this session only. Never saved."><input type="password" value={creds.password} onChange={(e) => setCreds({ ...creds, password: e.target.value })} autoComplete="off" /></Field>
        <datalist id="acl-users">{[...users, "default"].map((u) => <option key={u} value={u} />)}</datalist>
      </div>
      {tab === "data" && <DataExplorer base={base} creds={creds} />}
      {tab === "migrate" && <Migrate base={base} creds={creds} />}
      {tab === "compat" && <Compat base={base} creds={creds} />}
    </section>
  );
}

export function DataExplorer({ base, creds }: { base: string; creds: Creds }) {
  const [prefix, setPrefix] = useState("");
  const [rows, setRows] = useState<KeyRow[] | null>(null);
  const [cursor, setCursor] = useState("0");
  const [sel, setSel] = useState<any>(null);
  const [form, setForm] = useState({ key: "", value: "", ttl_seconds: 0 });
  const [err, setErr] = useState("");
  const [ok, setOk] = useState("");
  const h = credHeaders(creds);
  async function load(more = false) {
    setErr("");
    try {
      const p = new URLSearchParams({ prefix, cursor: more ? cursor : "0", count: "100" });
      const r = await api<{ cursor: string; keys: KeyRow[] }>("GET", base + "/data/keys?" + p.toString(), undefined, h);
      setRows(more && rows ? [...rows, ...r.keys] : r.keys); setCursor(r.cursor);
    } catch (x) { setErr(errText(x)); }
  }
  async function open(k: string) {
    setErr("");
    try { const v = await api<any>("GET", base + "/data/key?key=" + encodeURIComponent(k), undefined, h); setSel(v); if (v.type === "string") setForm({ key: k, value: v.value ?? "", ttl_seconds: v.ttl_ms > 0 ? Math.round(v.ttl_ms / 1000) : 0 }); }
    catch (x) { setErr(errText(x)); }
  }
  async function save(e: FormEvent) {
    e.preventDefault(); setErr(""); setOk("");
    try { await api("PUT", base + "/data/key", form, h); setOk("Saved " + form.key + "."); await load(); await open(form.key); } catch (x) { setErr(errText(x)); }
  }
  return (
    <div className="explorer">
      {err && <Notice kind="error">{err}</Notice>}
      {ok && <Notice kind="ok">{ok}</Notice>}
      <form className="row" role="search" onSubmit={(e) => { e.preventDefault(); load(); }}>
        <input aria-label="Key prefix" placeholder="prefix, e.g. session:" value={prefix} onChange={(e) => setPrefix(e.target.value)} />
        <button className="btn btn--primary">Scan keys</button>
      </form>
      <div className="cols">
        <div>
          <ul className="list keylist">
            {rows?.map((r) => <li key={r.key}><button className="link keylink" onClick={() => open(r.key)}><span className={"pill pill--type-" + r.type}>{r.type}</span> <code>{r.key}</code></button><small className="muted">{ttlText(r.ttl_ms)}</small></li>)}
            {rows && rows.length === 0 && <li className="empty">No keys match.</li>}
            {!rows && <li className="empty">Scan to list keys with their type and TTL.</li>}
          </ul>
          {rows && cursor !== "0" && <button className="btn btn--sm" onClick={() => load(true)}>Load more</button>}
        </div>
        <div className="inspector">
          {sel ? <>
            <div className="row row--between"><h3><code>{sel.key}</code> <span className={"pill pill--type-" + sel.type}>{sel.type}</span></h3>
              <Shredder label="Delete key" itemName={sel.key} onDelete={async () => { try { await api("DELETE", base + "/data/key?key=" + encodeURIComponent(sel.key), undefined, h); return { ok: true, soft: false }; } catch (x) { return { ok: false, error: errText(x) }; } }} onSettled={() => { setSel(null); load(); }} />
            </div>
            <p className="fine">TTL {ttlText(sel.ttl_ms)} · size {String(sel.size ?? "…")}{sel.truncated ? " · showing the first part" : ""}</p>
            <pre className="value"><code>{typeof sel.value === "string" ? sel.value : JSON.stringify(sel.value, null, 2)}</code></pre>
          </> : <p className="muted">Pick a key to inspect its value.</p>}
          <form className="form" onSubmit={save} aria-label="Set a string key">
            <h3>Set string key</h3>
            <Field label="Key"><input required maxLength={1024} value={form.key} onChange={(e) => setForm({ ...form, key: e.target.value })} /></Field>
            <Field label="Value"><textarea rows={3} value={form.value} onChange={(e) => setForm({ ...form, value: e.target.value })} /></Field>
            <Field label="TTL (seconds)" hint="0 keeps it without expiry."><input type="number" min={0} value={form.ttl_seconds} onChange={(e) => setForm({ ...form, ttl_seconds: Number(e.target.value) })} /></Field>
            <button className="btn">Save key</button>
          </form>
        </div>
      </div>
    </div>
  );
}

export function Migrate({ base, creds }: { base: string; creds: Creds }) {
  const [f, setF] = useState({ source_uri: "", prefix: "", batch_size: 100, replace: false });
  const [res, setRes] = useState<any>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  async function run(dry: boolean) {
    setBusy(true); setErr(""); setRes(null);
    try { setRes(await api("POST", base + "/migrate", { ...f, dry_run: dry }, credHeaders(creds))); } catch (x) { setErr(errText(x)); } finally { setBusy(false); }
  }
  return (
    <div className="form">
      <p className="muted">Copy keys from any RESP-compatible cache server into this instance with their values and remaining TTL. The source address is used for this run only and is never stored or logged.</p>
      <Field label="Source URI" hint="RESP connection URI with user:password@host:6379/0 (use TLS scheme for encrypted links)."><input type="password" autoComplete="off" spellCheck={false} value={f.source_uri} onChange={(e) => setF({ ...f, source_uri: e.target.value })} placeholder="cache-host:6379" /></Field>
      <div className="grid4">
        <Field label="Key prefix" hint="Optional."><input value={f.prefix} onChange={(e) => setF({ ...f, prefix: e.target.value })} placeholder="cache:" /></Field>
        <Field label="Batch size"><input type="number" min={1} max={5000} value={f.batch_size} onChange={(e) => setF({ ...f, batch_size: Number(e.target.value) })} /></Field>
        <label className="check check--box"><input type="checkbox" checked={f.replace} onChange={(e) => setF({ ...f, replace: e.target.checked })} /><span>Overwrite existing keys</span></label>
      </div>
      {err && <Notice kind="error">{err}</Notice>}
      <div className="row">
        <button className="btn" disabled={busy || !f.source_uri} onClick={() => run(true)}>Dry run</button>
        <button className="btn btn--primary" disabled={busy || !f.source_uri} onClick={() => run(false)}>{busy ? "Working…" : "Run live migration"}</button>
      </div>
      {res && <div className="stats result" aria-label="Migration result">
        <div className="stat"><span>{res.dry_run ? "Dry run" : "Migrated"}</span><strong>{res.dry_run ? "no writes" : res.migrated}</strong></div>
        <div className="stat"><span>Scanned</span><strong>{res.scanned}</strong></div>
        <div className="stat"><span>Skipped</span><strong>{res.skipped + res.existing}</strong></div>
        <div className="stat"><span>Expired</span><strong>{res.expired}</strong></div>
        <div className={"stat" + (res.errors ? " stat--warn" : " stat--ok")}><span>Errors</span><strong>{res.errors}</strong></div>
        <div className="stat"><span>Elapsed</span><strong>{res.elapsed_ms} ms</strong></div>
      </div>}
      {res?.by_type && <p className="fine">By type: {Object.entries(res.by_type).map(([k, v]) => k + " " + v).join(" · ")}</p>}
    </div>
  );
}

export function Compat({ base, creds }: { base: string; creds: Creds }) {
  const [res, setRes] = useState<{ report: { engine: string; version: string; protocol: number; tls: boolean; commands: number; checks: Check[] }; passed: number; total: number; elapsed_ms: number } | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  return (
    <div className="form">
      <div className="row row--between">
        <p className="muted">Runs read-only protocol checks (PING, HELLO 3, INFO, COMMAND COUNT, ACL WHOAMI and more) against this instance. Nothing is written.</p>
        <button className="btn btn--primary" disabled={busy} onClick={async () => { setBusy(true); setErr(""); try { setRes(await api("POST", base + "/compat", undefined, credHeaders(creds))); } catch (x) { setErr(errText(x)); } finally { setBusy(false); } }}>{busy ? "Checking…" : "Run compatibility check"}</button>
      </div>
      {err && <Notice kind="error">{err}</Notice>}
      {res && <>
        <p><strong>{res.passed}/{res.total} checks passed</strong> <span className="muted">· {res.report.engine} {res.report.version} · RESP{res.report.protocol} · {res.report.commands} commands · {res.elapsed_ms} ms</span></p>
        <div className="table" role="table" aria-label="Compatibility results">
          <div className="tr th" role="row"><span>Check</span><span>Result</span><span>Detail</span></div>
          {res.report.checks.map((c) => <div className="tr" role="row" key={c.name}><span><code>{c.name}</code></span><span><span className={"pill pill--" + (c.ok ? "running" : "stopped")}>{c.ok ? "pass" : "fail"}</span></span><span className="muted">{c.detail}</span></div>)}
        </div>
      </>}
    </div>
  );
}
