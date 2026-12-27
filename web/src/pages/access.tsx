import { useEffect, useState } from "react";
import { api, date } from "../api";
import { Notice, errText } from "../components/ui";

export type TokenRow = { id: string; name: string; kind: string; prefix: string; scopes: string[]; created_by?: string; created_at: number; expires_at: number; last_used_at?: number; revoked_at?: number };

const USER_SCOPES = ["account:read", "instances:read", "instances:write", "memory:read", "memory:write", "monitoring:read", "billing:read", "tokens:manage"];
const ADMIN_SCOPES = ["admin:ops:read", "admin:users:read", "admin:audit:read", "admin:crm:read", "admin:crm:write", "admin:coupons:read", "admin:coupons:write", "admin:tokens:manage"];

function ScopePicker({ all, value, onChange, legend }: { all: string[]; value: string[]; onChange: (v: string[]) => void; legend: string }) {
  return (
    <fieldset className="token-scopes">
      <legend className="fine">{legend}</legend>
      {all.map((s) => (
        <label key={s}><input type="checkbox" checked={value.includes(s)} onChange={(e) => onChange(e.target.checked ? [...value, s] : value.filter((x) => x !== s))} />{s}</label>
      ))}
    </fieldset>
  );
}

function TokenTable({ rows, onRevoke }: { rows: TokenRow[]; onRevoke: (t: TokenRow) => Promise<void> }) {
  return (
    <ul className="list">
      {rows.map((t) => (
        <li key={t.id}>
          <span><strong>{t.name}</strong> · <code>{t.prefix || "cmo_"}…</code> · {t.kind === "admin_global" ? "Global" : t.kind === "admin_fine" ? "Fine-grained" : "Account"} · {(t.scopes || []).join(", ")}
            <br /><small className="muted">created {date(t.created_at)} · expires {date(t.expires_at)} · last used {t.last_used_at ? date(t.last_used_at) : "never"}{t.created_by ? " · by " + t.created_by : ""}{t.revoked_at ? " · revoked" : ""}</small></span>
          {!t.revoked_at && <button type="button" className="btn btn--sm" onClick={() => onRevoke(t)} aria-label={"Revoke " + t.name}>Revoke</button>}
        </li>
      ))}
      {rows.length === 0 && <li className="empty">No tokens yet.</li>}
    </ul>
  );
}

/** User-account API tokens with scopes, plus connected apps and OAuth apps. */
export function AccountAccess() {
  const [rows, setRows] = useState<TokenRow[]>([]);
  const [name, setName] = useState("cli");
  const [scopes, setScopes] = useState<string[]>([]);
  const [fresh, setFresh] = useState("");
  const [err, setErr] = useState("");
  const [apps, setApps] = useState<{ id: string; client_name: string; scopes: string[]; created_at: number }[]>([]);
  const [clients, setClients] = useState<{ id: string; name: string; redirect_uris: string[] }[]>([]);
  const [appName, setAppName] = useState("");
  const [redirect, setRedirect] = useState("");
  const load = async () => {
    try {
      const [t, a, c] = await Promise.all([
        api<{ tokens: TokenRow[] }>("GET", "/api/v1/account/tokens/scoped"),
        api<{ connected_apps: typeof apps }>("GET", "/api/v1/account/connected-apps"),
        api<{ clients: typeof clients }>("GET", "/api/v1/account/oauth-clients"),
      ]);
      setRows(t.tokens); setApps(a.connected_apps); setClients(c.clients);
    } catch (x) { setErr(errText(x)); }
  };
  useEffect(() => { void load(); }, []);
  return (
    <>
      <section className="surface form" aria-labelledby="acct-tokens">
        <h2 id="acct-tokens">Account API tokens</h2>
        <p className="muted">User-account tokens are limited to your own account and the scopes you pick. Leave every scope unchecked for full access to your account. A token is shown once; we store only its hash.</p>
        {err && <Notice kind="error">{err}</Notice>}
        {fresh && <Notice kind="ok">New token (copy it now, it will not be shown again): <code className="secret">{fresh}</code> <button className="link" onClick={() => setFresh("")}>Done</button></Notice>}
        <TokenTable rows={rows} onRevoke={async (t) => { try { await api("DELETE", "/api/v1/account/tokens/scoped/" + t.id); await load(); } catch (x) { setErr(errText(x)); } }} />
        <form className="form" onSubmit={async (e) => { e.preventDefault(); setErr(""); try { const r = await api<{ token: string }>("POST", "/api/v1/account/tokens/scoped", { name, scopes }); setFresh(r.token); await load(); } catch (x) { setErr(errText(x)); } }}>
          <input aria-label="Account token name" maxLength={64} required value={name} onChange={(e) => setName(e.target.value)} />
          <ScopePicker all={USER_SCOPES} value={scopes} onChange={setScopes} legend="Scopes (optional)" />
          <button className="btn">Create account token</button>
        </form>
      </section>
      <section className="surface form" aria-labelledby="connected-apps">
        <h2 id="connected-apps">Connected apps</h2>
        <p className="muted">Outside websites, plugins and connectors you approved on the Cache Me Outside Authorize page. Revoking cuts off their access immediately.</p>
        <ul className="list">
          {apps.map((a) => <li key={a.id}><span><strong>{a.client_name}</strong> · {a.scopes.join(", ")} · connected {date(a.created_at)}</span><button type="button" className="btn btn--sm" onClick={async () => { await api("DELETE", "/api/v1/account/connected-apps/" + a.id); await load(); }}>Revoke</button></li>)}
          {apps.length === 0 && <li className="empty">No connected apps.</li>}
        </ul>
        <h3>Apps you registered</h3>
        <p className="muted">Register an OAuth app to let it send users to the Cache Me Outside Authorize page (authorization code + PKCE).</p>
        <ul className="list">
          {clients.map((c) => <li key={c.id}><span><strong>{c.name}</strong> · <code>{c.id}</code><br /><small className="muted">{c.redirect_uris.join(", ")}</small></span><button type="button" className="btn btn--sm" onClick={async () => { await api("DELETE", "/api/v1/account/oauth-clients/" + c.id); await load(); }}>Delete</button></li>)}
          {clients.length === 0 && <li className="empty">No registered apps.</li>}
        </ul>
        <form className="row" onSubmit={async (e) => { e.preventDefault(); setErr(""); try { await api("POST", "/api/v1/account/oauth-clients", { name: appName, redirect_uris: redirect.split(/[\s,]+/).filter(Boolean) }); setAppName(""); setRedirect(""); await load(); } catch (x) { setErr(errText(x)); } }}>
          <input aria-label="App name" placeholder="App name" maxLength={64} required value={appName} onChange={(e) => setAppName(e.target.value)} />
          <input aria-label="Redirect URIs" placeholder="https://example.com/callback" required value={redirect} onChange={(e) => setRedirect(e.target.value)} />
          <button className="btn">Register app</button>
        </form>
      </section>
    </>
  );
}

/** Admin dashboard API tokens: Global and fine-grained. */
export function AdminTokens() {
  const [rows, setRows] = useState<TokenRow[]>([]);
  const [name, setName] = useState("godesk-direct");
  const [kind, setKind] = useState<"global" | "fine">("fine");
  const [scopes, setScopes] = useState<string[]>(["admin:ops:read"]);
  const [fresh, setFresh] = useState("");
  const [err, setErr] = useState("");
  const load = async () => { try { setRows((await api<{ tokens: TokenRow[] }>("GET", "/api/v1/admin/tokens")).tokens); } catch (x) { setErr(errText(x)); } };
  useEffect(() => { void load(); }, []);
  return (
    <>
      <header className="dash__head"><div><h1>Admin API tokens</h1><p className="muted">Global tokens give GoDesk full admin API access for direct requests. Fine-grained tokens carry only the admin scopes you choose.</p></div></header>
      <section className="surface form">
        {err && <Notice kind="error">{err}</Notice>}
        {fresh && <Notice kind="ok">New admin token (copy it now, it will not be shown again): <code className="secret">{fresh}</code> <button className="link" onClick={() => setFresh("")}>Done</button></Notice>}
        <TokenTable rows={rows} onRevoke={async (t) => { try { await api("DELETE", "/api/v1/admin/tokens/" + t.id); await load(); } catch (x) { setErr(errText(x)); } }} />
        <form className="form" onSubmit={async (e) => { e.preventDefault(); setErr(""); try { const r = await api<{ token: string }>("POST", "/api/v1/admin/tokens", kind === "global" ? { name, kind } : { name, kind, scopes }); setFresh(r.token); await load(); } catch (x) { setErr(errText(x)); } }}>
          <input aria-label="Admin token name" maxLength={64} required value={name} onChange={(e) => setName(e.target.value)} />
          <label>Type <select aria-label="Admin token type" value={kind} onChange={(e) => setKind(e.target.value as "global" | "fine")}><option value="fine">Fine-grained</option><option value="global">Global</option></select></label>
          {kind === "fine" && <ScopePicker all={ADMIN_SCOPES} value={scopes} onChange={setScopes} legend="Admin scopes" />}
          <button className="btn btn--primary">Create admin token</button>
        </form>
      </section>
    </>
  );
}
