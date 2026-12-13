import { useState, type FormEvent } from "react";
import { api, date } from "../api";
import { Field, Notice, errText, useApi } from "../components/ui";
import { Shredder } from "../components/Shredder";

const TABS = [["history", "History"], ["brief", "Brief & reflect"], ["transfer", "Export & import"], ["artifacts", "Artefacts"], ["checkpoints", "Checkpoints"], ["locks", "Locks"], ["eval", "Recall eval"], ["mcp", "MCP & agents"]] as const;
type Tab = (typeof TABS)[number][0];

const download = (name: string, blob: Blob) => { const u = URL.createObjectURL(blob); const a = document.createElement("a"); a.href = u; a.download = name; a.click(); setTimeout(() => URL.revokeObjectURL(u), 1000); };

export function MemoryTools({ bank, onChange }: { bank: string; onChange: () => void }) {
  const [tab, setTab] = useState<Tab>("history");
  const base = "/api/memory/banks/" + encodeURIComponent(bank);
  return (
    <section className="surface form memtools">
      <nav className="pipeline tabs" role="tablist" aria-label="Memory tools">
        {TABS.map(([k, t]) => <button key={k} role="tab" aria-selected={tab === k} className={tab === k ? "on" : ""} onClick={() => setTab(k)}>{t}</button>)}
      </nav>
      {tab === "history" && <History base={base} />}
      {tab === "brief" && <BriefReflect base={base} onChange={onChange} />}
      {tab === "transfer" && <Transfer base={base} bank={bank} onChange={onChange} />}
      {tab === "artifacts" && <Artifacts base={base} />}
      {tab === "checkpoints" && <Checkpoints base={base} onChange={onChange} />}
      {tab === "locks" && <Locks base={base} onChange={onChange} />}
      {tab === "eval" && <Eval base={base} />}
      {tab === "mcp" && <Mcp bank={bank} />}
    </section>
  );
}

function History({ base }: { base: string }) {
  const [key, setKey] = useState("");
  const [asOf, setAsOf] = useState("");
  const [q, setQ] = useState<string | null>(null);
  const list = useApi<{ memories: any[] }>(q);
  return (
    <div className="form">
      <p className="muted">See every revision of a key, or what the bank looked like at a point in time.</p>
      <form className="row" onSubmit={(e: FormEvent) => { e.preventDefault(); const p = new URLSearchParams({ history: "true", limit: "100" }); if (key) p.set("key", key); if (asOf) p.set("as_of", String(Math.floor(new Date(asOf).getTime() / 1000))); setQ(base + "/memories?" + p.toString()); }}>
        <input aria-label="Key" placeholder="key, e.g. db.engine" value={key} onChange={(e) => setKey(e.target.value)} />
        <input aria-label="As of" type="datetime-local" value={asOf} onChange={(e) => setAsOf(e.target.value)} />
        <button className="btn">Show history</button>
      </form>
      {list.error && <Notice kind="error">{list.error}</Notice>}
      <ul className="list">{list.data?.memories.map((m) => <li key={m.id}><span><span className="pill pill--pending">{m.kind}</span> {m.key && <code>{m.key}</code>} {m.content}</span><small className="muted">{date(m.created_at)}{m.superseded_at ? " · superseded" : ""}</small></li>)}
        {list.data?.memories.length === 0 && <li className="empty">No revisions.</li>}</ul>
    </div>
  );
}

function BriefReflect({ base, onChange }: { base: string; onChange: () => void }) {
  const [session, setSession] = useState("");
  const brief = useApi<any>(base + "/brief" + (session ? "?session=" + encodeURIComponent(session) : ""));
  const refl = useApi<any>(base + "/reflect");
  const [msg, setMsg] = useState("");
  return (
    <div className="cols">
      <div className="form">
        <h3>Session brief</h3>
        <input aria-label="Session" placeholder="session (optional)" value={session} onChange={(e) => setSession(e.target.value)} />
        {brief.error && <Notice kind="error">{brief.error}</Notice>}
        <pre className="value"><code>{brief.data ? JSON.stringify(brief.data, null, 2) : "…"}</code></pre>
      </div>
      <div className="form">
        <h3>Reflect & consolidate</h3>
        {refl.data && <p>{refl.data.live} live · {refl.data.superseded} superseded · {refl.data.expired} expired · {refl.data.duplicates} duplicates</p>}
        {refl.data?.churning_keys?.length > 0 && <p className="fine">Churning keys: {refl.data.churning_keys.map((k: any) => k.key + " (" + k.revisions + ")").join(", ")}</p>}
        {msg && <Notice kind="ok">{msg}</Notice>}
        <button className="btn" onClick={async () => { const r = await api<any>("POST", base + "/sweep"); setMsg("Swept " + r.removed + " expired or past-retention memories."); refl.reload(); onChange(); }}>Sweep expired</button>
      </div>
    </div>
  );
}

function Transfer({ base, bank, onChange }: { base: string; bank: string; onChange: () => void }) {
  const [text, setText] = useState("");
  const [msg, setMsg] = useState("");
  const [err, setErr] = useState("");
  return (
    <div className="form">
      {err && <Notice kind="error">{err}</Notice>}
      {msg && <Notice kind="ok">{msg}</Notice>}
      <div className="row">
        <button className="btn btn--primary" onClick={async () => { try { const d = await api("GET", base + "/export"); download(bank + "-memory.json", new Blob([JSON.stringify(d, null, 2)], { type: "application/json" })); } catch (x) { setErr(errText(x)); } }}>Download export (JSON)</button>
        <label className="btn">Load file<input type="file" accept="application/json" hidden onChange={async (e) => { const f = e.target.files?.[0]; if (f) setText(await f.text()); }} /></label>
      </div>
      <Field label="Import JSON" hint="Paste a cmo-memory-v1 export. Duplicates are skipped."><textarea rows={6} value={text} onChange={(e) => setText(e.target.value)} spellCheck={false} /></Field>
      <button className="btn" disabled={!text.trim()} onClick={async () => { setErr(""); setMsg(""); try { const r = await api<any>("POST", base + "/import", JSON.parse(text)); setMsg("Imported " + r.added + " memories (" + r.duplicates + " duplicates skipped)."); setText(""); onChange(); } catch (x) { setErr(x instanceof SyntaxError ? "That is not valid JSON." : errText(x)); } }}>Import</button>
    </div>
  );
}

function Artifacts({ base }: { base: string }) {
  const list = useApi<{ artifacts: { hash: string; name: string; mime: string; size: number; created_at: number }[]; quota_bytes: number }>(base + "/artifacts");
  const [err, setErr] = useState("");
  async function upload(f: File) {
    setErr("");
    try {
      const buf = new Uint8Array(await f.arrayBuffer());
      let bin = ""; for (let i = 0; i < buf.length; i += 0x8000) bin += String.fromCharCode(...buf.subarray(i, i + 0x8000));
      await api("POST", base + "/artifacts", { name: f.name, mime: f.type || "application/octet-stream", data_base64: btoa(bin) }); list.reload();
    } catch (x) { setErr(errText(x)); }
  }
  return (
    <div className="form">
      {(err || list.error) && <Notice kind="error">{err || list.error}</Notice>}
      <label className="btn btn--primary">Upload artefact<input type="file" hidden onChange={(e) => { const f = e.target.files?.[0]; if (f) upload(f); }} /></label>
      <ul className="list">{list.data?.artifacts.map((a) => (
        <li key={a.hash}><span><strong>{a.name}</strong> <small className="muted">{a.mime} · {a.size} bytes</small><br /><code className="fine">sha256 {a.hash}</code></span>
          <span className="row"><button className="btn btn--sm" onClick={async () => { const r = await fetch(base + "/artifacts/" + a.hash, { credentials: "same-origin" }); if (r.ok) download(a.name, await r.blob()); else setErr("Download failed."); }}>Download</button>
            <Shredder label="Delete" itemName={a.name} onDelete={async () => { try { await api("DELETE", base + "/artifacts/" + a.hash); return { ok: true, soft: false }; } catch (x) { return { ok: false, error: errText(x) }; } }} onSettled={list.reload} /></span>
        </li>))}
        {list.data?.artifacts.length === 0 && <li className="empty">No artefacts yet.</li>}</ul>
    </div>
  );
}

function Checkpoints({ base, onChange }: { base: string; onChange: () => void }) {
  const list = useApi<{ checkpoints: { id: string; name: string; count: number; created_at: number }[] }>(base + "/checkpoints");
  const [name, setName] = useState("");
  const [msg, setMsg] = useState("");
  const [err, setErr] = useState("");
  return (
    <div className="form">
      {(err || list.error) && <Notice kind="error">{err || list.error}</Notice>}
      {msg && <Notice kind="ok">{msg}</Notice>}
      <form className="row" onSubmit={async (e: FormEvent) => { e.preventDefault(); setErr(""); try { await api("POST", base + "/checkpoints", { name }); setName(""); list.reload(); } catch (x) { setErr(errText(x)); } }}>
        <input aria-label="Checkpoint name" placeholder="before-refactor" required value={name} onChange={(e) => setName(e.target.value)} />
        <button className="btn btn--primary">Save checkpoint</button>
      </form>
      <ul className="list">{list.data?.checkpoints.map((c) => (
        <li key={c.id}><span><strong>{c.name}</strong> · {c.count} memories · {date(c.created_at)}</span>
          <button className="btn btn--sm" onClick={async () => { setErr(""); try { const r = await api<any>("POST", base + "/checkpoints/" + c.id + "/restore"); setMsg("Restored " + r.restored + " memories, retired " + r.retired + "."); onChange(); } catch (x) { setErr(errText(x)); } }}>Restore</button></li>))}
        {list.data?.checkpoints.length === 0 && <li className="empty">No checkpoints yet.</li>}</ul>
    </div>
  );
}

function Locks({ base, onChange }: { base: string; onChange: () => void }) {
  const list = useApi<{ locks: { name: string; owner: string; expires_at: number }[] }>(base + "/locks");
  const [f, setF] = useState({ name: "", owner: "dashboard", ttl_seconds: 300 });
  const [tokens, setTokens] = useState<Record<string, string>>({});
  const [err, setErr] = useState("");
  return (
    <div className="form">
      {(err || list.error) && <Notice kind="error">{err || list.error}</Notice>}
      <form className="row" onSubmit={async (e: FormEvent) => { e.preventDefault(); setErr(""); try { const l = await api<any>("POST", base + "/locks/" + encodeURIComponent(f.name), { owner: f.owner, ttl_seconds: f.ttl_seconds }); setTokens({ ...tokens, [f.name]: l.token }); list.reload(); onChange(); } catch (x) { setErr(errText(x)); } }}>
        <input aria-label="Lock name" placeholder="deploy" required value={f.name} onChange={(e) => setF({ ...f, name: e.target.value })} />
        <input aria-label="Owner" value={f.owner} onChange={(e) => setF({ ...f, owner: e.target.value })} />
        <input aria-label="Lease seconds" type="number" min={1} max={86400} value={f.ttl_seconds} onChange={(e) => setF({ ...f, ttl_seconds: Number(e.target.value) })} />
        <button className="btn btn--primary">Acquire lease</button>
      </form>
      <ul className="list">{list.data?.locks.map((l) => (
        <li key={l.name}><span><strong>{l.name}</strong> · held by {l.owner} · until {new Date(l.expires_at * 1000).toLocaleTimeString()}</span>
          {tokens[l.name] ? <button className="btn btn--sm" onClick={async () => { setErr(""); try { await api("DELETE", base + "/locks/" + encodeURIComponent(l.name) + "?token=" + encodeURIComponent(tokens[l.name])); list.reload(); onChange(); } catch (x) { setErr(errText(x)); } }}>Release</button> : <small className="muted">held elsewhere</small>}</li>))}
        {list.data?.locks.length === 0 && <li className="empty">No leases held.</li>}</ul>
    </div>
  );
}

function Eval({ base }: { base: string }) {
  const [text, setText] = useState('[{"query": "database", "expect": ["db.engine"]}]');
  const [res, setRes] = useState<any>(null);
  const [err, setErr] = useState("");
  return (
    <div className="form">
      <Field label="Cases" hint="JSON list of {query, expect: [keys or ids]}. Scored on hit rate and MRR at k=5."><textarea rows={4} value={text} onChange={(e) => setText(e.target.value)} spellCheck={false} /></Field>
      <button className="btn btn--primary" onClick={async () => { setErr(""); try { setRes(await api("POST", base + "/eval", { k: 5, cases: JSON.parse(text) })); } catch (x) { setErr(x instanceof SyntaxError ? "That is not valid JSON." : errText(x)); } }}>Run evaluation</button>
      {err && <Notice kind="error">{err}</Notice>}
      {res && <p><strong>Hit rate {(res.hit_rate * 100).toFixed(0)}%</strong> · MRR {res.mrr.toFixed(2)} · {res.results.map((r: any) => r.query + (r.hit ? " ✓ #" + r.rank : " ✗")).join(" · ")}</p>}
    </div>
  );
}

function Mcp({ bank }: { bank: string }) {
  const tools = useApi<{ server: string; auth: string; tools: { name: string; description: string; method: string; path: string }[] }>("/api/memory/mcp-tools");
  const origin = typeof location === "undefined" ? "" : location.origin;
  const cfg = JSON.stringify({ mcpServers: { "cache-me-outside-memory": { url: origin + "/api/memory/mcp-tools", headers: { Authorization: "Bearer <API token from Account>" }, env: { CMO_MEMORY_BANK: bank } } } }, null, 2);
  const [copied, setCopied] = useState(false);
  return (
    <div className="form">
      <p className="muted">Give your agents this memory bank. Create an API token on the Account page, then add this to your MCP client.</p>
      <pre className="value"><code>{cfg}</code></pre>
      <button className="btn btn--sm" onClick={async () => { try { await navigator.clipboard.writeText(cfg); setCopied(true); setTimeout(() => setCopied(false), 1500); } catch { /* clipboard unavailable */ } }}>{copied ? "Copied" : "Copy config"}</button>
      {tools.error && <Notice kind="error">{tools.error}</Notice>}
      <ul className="list">{tools.data?.tools.map((t) => <li key={t.name}><span><code>{t.name}</code> {t.description}</span><small className="muted">{t.method} {t.path}</small></li>)}</ul>
    </div>
  );
}
