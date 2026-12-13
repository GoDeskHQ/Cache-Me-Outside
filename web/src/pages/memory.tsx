import { useState, type FormEvent } from "react";
import { api, date } from "../api";
import { Field, Notice, Stat, errText, useApi } from "../components/ui";
import { Shredder } from "../components/Shredder";
import { MemoryTools } from "./memory-tools";

export const KINDS = ["fact", "preference", "decision", "event", "note", "status", "context"] as const;
type Bank = { id: string; name: string; retention_days: number; created_at: number };
type Mem = { id: string; kind: string; key?: string; content: string; tags?: string; session?: string; created_at: number; score?: number };

/** Builds the recall URL for a bank. */
export function recallPath(bank: string, q: string, kind: string) {
  const p = new URLSearchParams({ limit: "50" });
  if (q.trim()) p.set("q", q.trim());
  if (kind) p.set("kind", kind);
  return "/api/memory/banks/" + encodeURIComponent(bank) + "/memories?" + p.toString();
}

export function Memory() {
  const banks = useApi<{ banks: Bank[]; encrypted: boolean }>("/api/memory/banks");
  const [sel, setSel] = useState("");
  const [name, setName] = useState("");
  const [err, setErr] = useState("");
  const current = sel || banks.data?.banks[0]?.name || "";
  return (
    <>
      <header className="dash__head"><div><h1>Agent memory</h1><p className="muted">Typed, searchable memory for your agents. Newer memories with the same key replace older ones, and history stays recallable.</p></div></header>
      {(banks.error || err) && <Notice kind="error">{banks.error || err}</Notice>}
      <div className="toolbar">
        <nav className="pipeline" aria-label="Memory banks">
          {banks.data?.banks.map((b) => <button key={b.id} className={current === b.name ? "on" : ""} onClick={() => setSel(b.name)}>{b.name}</button>)}
          {banks.data?.banks.length === 0 && <span className="fine">No banks yet.</span>}
        </nav>
        <form className="row" onSubmit={async (e: FormEvent) => { e.preventDefault(); setErr(""); try { await api("POST", "/api/memory/banks", { name }); setSel(name); setName(""); banks.reload(); } catch (x) { setErr(errText(x)); } }}>
          <input aria-label="New bank name" placeholder="new-bank" required pattern="[a-z][a-z0-9\-]{1,38}[a-z0-9]" value={name} onChange={(e) => setName(e.target.value)} />
          <button className="btn">Create bank</button>
        </form>
      </div>
      {banks.data && <p className="fine">Encryption at rest: {banks.data.encrypted ? "on (AES-256-GCM)" : "off for this deployment"}</p>}
      {current && <BankView key={current} bank={current} />}
    </>
  );
}

function BankView({ bank }: { bank: string }) {
  const base = "/api/memory/banks/" + encodeURIComponent(bank);
  const brief = useApi<any>(base + "/brief");
  const [q, setQ] = useState("");
  const [kind, setKind] = useState("");
  const [search, setSearch] = useState({ q: "", kind: "" });
  const list = useApi<{ memories: Mem[] }>(recallPath(bank, search.q, search.kind));
  const [form, setForm] = useState({ kind: "fact", key: "", content: "" });
  const [msg, setMsg] = useState("");
  const [err, setErr] = useState("");
  const counts = brief.data?.counts ?? {};
  return (
    <>
      <div className="stats">
        {KINDS.slice(0, 5).map((k) => <Stat key={k} label={k} value={counts[k] ?? 0} />)}
        <Stat label="Locks held" value={brief.data?.locks?.length ?? 0} />
      </div>
      {brief.data?.status && <Notice kind="info"><strong>Status:</strong> {brief.data.status.content}</Notice>}
      {err && <Notice kind="error">{err}</Notice>}
      {msg && <Notice kind="ok">{msg}</Notice>}
      <div className="cols">
        <form className="surface form" onSubmit={async (e: FormEvent) => {
          e.preventDefault(); setErr(""); setMsg("");
          try {
            const r = await api<any>("POST", base + "/memories", form.key ? form : { kind: form.kind, content: form.content });
            setMsg(r.duplicate ? "Already remembered." : r.superseded ? "Remembered; it replaces the previous memory for that key." : "Remembered.");
            setForm({ ...form, content: "" }); list.reload(); brief.reload();
          } catch (x) { setErr(errText(x)); }
        }}>
          <h2>Remember</h2>
          <Field label="Kind"><select value={form.kind} onChange={(e) => setForm({ ...form, kind: e.target.value })}>{KINDS.map((k) => <option key={k}>{k}</option>)}</select></Field>
          <Field label="Key" hint="Optional. A new memory with the same key supersedes the old one."><input value={form.key} pattern="[A-Za-z0-9][A-Za-z0-9_.:\/\-]{0,127}" onChange={(e) => setForm({ ...form, key: e.target.value })} placeholder="db.engine" /></Field>
          <Field label="Content"><textarea required maxLength={16384} rows={4} value={form.content} onChange={(e) => setForm({ ...form, content: e.target.value })} /></Field>
          <button className="btn btn--primary">Remember</button>
        </form>
        <section className="surface form">
          <h2>Recall</h2>
          <form className="row" role="search" onSubmit={(e: FormEvent) => { e.preventDefault(); setSearch({ q, kind }); }}>
            <input aria-label="Search memories" placeholder="search" value={q} onChange={(e) => setQ(e.target.value)} />
            <select aria-label="Kind filter" value={kind} onChange={(e) => setKind(e.target.value)}><option value="">any kind</option>{KINDS.map((k) => <option key={k}>{k}</option>)}</select>
            <button className="btn">Search</button>
          </form>
          {list.error && <Notice kind="error">{list.error}</Notice>}
          <ul className="list">
            {list.data?.memories.map((m) => (
              <li key={m.id}><span><span className={"pill pill--" + (m.kind === "decision" || m.kind === "status" ? "running" : "pending")}>{m.kind}</span> {m.key && <code>{m.key}</code>} {m.content} <small className="muted">· {date(m.created_at)}</small></span>
                <Shredder label="Forget" itemName={m.key || m.id} onDelete={async () => { try { await api("DELETE", base + "/memories/" + m.id); return { ok: true, soft: false }; } catch (x) { return { ok: false, error: errText(x) }; } }} onSettled={() => { list.reload(); brief.reload(); }} />
              </li>))}
            {list.data?.memories.length === 0 && <li className="empty">Nothing matches.</li>}
          </ul>
        </section>
      </div>
      <MemoryTools bank={bank} onChange={() => { list.reload(); brief.reload(); }} />
    </>
  );
}
