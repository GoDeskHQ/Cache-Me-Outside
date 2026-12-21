import { useEffect, useState, type FormEvent } from "react";
import { api, date, discounted, money, type BillingConfig, type Instance } from "../api";
import { Link, useRoute } from "../router";
import { useSession } from "../session";
import { Field, Notice, Stat, errText, useApi } from "../components/ui";
import { Shredder } from "../components/Shredder";
import { PlanCards } from "./public-info";
import { InstanceTools } from "./tools";

const POLICIES = ["allkeys-lru", "allkeys-lfu", "allkeys-random", "volatile-lru", "volatile-lfu", "volatile-random", "volatile-ttl", "noeviction"];

export function Instances() {
  const { data, error, reload } = useApi<{ instances: Instance[] }>("/api/instances");
  const [f, setF] = useState({ name: "", memory_mb: 256, eviction_policy: "allkeys-lru", encrypted: false });
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  async function create(e: FormEvent) {
    e.preventDefault(); setBusy(true); setErr("");
    try { await api("POST", "/api/instances", f); setF({ ...f, name: "" }); reload(); }
    catch (x) { setErr(errText(x)); } finally { setBusy(false); }
  }
  return (
    <>
      <header className="dash__head"><div><h1>Instances</h1><p className="muted">Managed RESP-compatible cache instances you own. Only you can see them.</p></div></header>
      {error && <Notice kind="error">{error}</Notice>}
      <div className="table surface" role="table" aria-label="Your instances">
        <div className="tr th" role="row"><span>Name</span><span>Status</span><span>Memory</span><span>Eviction</span><span>Encryption</span><span>Created</span></div>
        {data?.instances.length === 0 && <p className="empty">No instances yet. Create your first one below.</p>}
        {data?.instances.map((i) => (
          <div className="tr" role="row" key={i.id}>
            <span><Link to={"/app/instances/" + i.id}>{i.name}</Link></span>
            <span><span className={"pill pill--" + i.status}>{i.status}</span></span>
            <span>{i.memory_mb} MB</span><span><code>{i.eviction_policy}</code></span>
            <span>{i.encrypted ? "At rest" : "Off"}</span><span>{date(i.created_at)}</span>
          </div>
        ))}
      </div>
      <form className="surface form inline-form" onSubmit={create} aria-label="Create an instance">
        <h2>New instance</h2>
        {err && <Notice kind="error">{err}</Notice>}
        <div className="grid4">
          <Field label="Name" hint="3–40 lowercase letters, digits or dashes."><input required pattern="[a-z][a-z0-9\-]{1,38}[a-z0-9]" value={f.name} onChange={(e) => setF({ ...f, name: e.target.value })} /></Field>
          <Field label="Memory (MB)"><input type="number" min={64} max={65536} step={64} value={f.memory_mb} onChange={(e) => setF({ ...f, memory_mb: Number(e.target.value) })} /></Field>
          <Field label="Eviction policy"><select value={f.eviction_policy} onChange={(e) => setF({ ...f, eviction_policy: e.target.value })}>{POLICIES.map((p) => <option key={p}>{p}</option>)}</select></Field>
          <label className="check check--box"><input type="checkbox" checked={f.encrypted} onChange={(e) => setF({ ...f, encrypted: e.target.checked })} /><span>Encrypt at rest</span></label>
        </div>
        <button className="btn btn--primary" disabled={busy}>{busy ? "Creating…" : "Create instance"}</button>
      </form>
    </>
  );
}

export function InstanceDetail({ id }: { id: string }) {
  const { go } = useRoute();
  const base = "/api/instances/" + id;
  const inst = useApi<Instance & { settings: Record<string, string> }>(base);
  const metrics = useApi<any>(base + "/metrics");
  const acl = useApi<{ acl_users: { username: string; rules: string; created_at: number }[] }>(base + "/acl-users");
  const keys = useApi<{ keys: { id: string; scope: string; prefix: string; expires_at: number }[] }>(base + "/keys");
  const [secret, setSecret] = useState<{ label: string; value: string } | null>(null);
  const [err, setErr] = useState("");
  const [cfg, setCfg] = useState<{ memory_mb: number; eviction_policy: string; maxclients: string } | null>(null);
  const [aclForm, setAclForm] = useState({ username: "", rules: "" });
  const [keyForm, setKeyForm] = useState({ scope: "ro", prefix: "", ttl_days: 90 });
  const i = inst.data;
  useEffect(() => { if (i) setCfg({ memory_mb: i.memory_mb, eviction_policy: i.eviction_policy, maxclients: i.settings?.maxclients ?? "" }); }, [i?.id, i?.memory_mb, i?.eviction_policy]); // eslint-disable-line react-hooks/exhaustive-deps

  const act = async (fn: () => Promise<unknown>) => { setErr(""); try { await fn(); } catch (x) { setErr(errText(x)); } };
  if (inst.error) return <Notice kind="error">{inst.error}</Notice>;
  if (!i || !cfg) return <p className="muted">Loading…</p>;
  const m = metrics.data;
  return (
    <>
      <header className="dash__head">
        <div><p className="crumb"><Link to="/app">Instances</Link> /</p><h1>{i.name} <span className={"pill pill--" + i.status}>{i.status}</span></h1></div>
        <div className="row">
          {i.status === "running"
            ? <button className="btn" onClick={() => act(async () => { inst.setData(await api("POST", base + "/stop")); })}>Stop</button>
            : <button className="btn btn--primary" onClick={() => act(async () => { inst.setData(await api("POST", base + "/start")); })}>Start</button>}
        </div>
      </header>
      {err && <Notice kind="error">{err}</Notice>}
      {secret && <Notice kind="ok"><strong>{secret.label}</strong> (shown once, store it now): <code className="secret">{secret.value}</code> <button className="link" onClick={() => setSecret(null)}>Done</button></Notice>}
      <div className="stats">
        <Stat label="Max memory" value={m ? Math.round(m.max_memory_bytes / 1048576) + " MB" : "…"} />
        <Stat label="Used" value={m ? Math.round(m.used_memory_bytes / 1048576) + " MB" : "…"} />
        <Stat label="Keys" value={m?.keys ?? "…"} />
        <Stat label="Ops/s" value={m?.ops_per_sec ?? "…"} />
        <Stat label="Hit ratio" value={m ? (m.hit_ratio * 100).toFixed(1) + "%" : "…"} />
        <Stat label="Encryption" value={i.encrypted ? "At rest" : "Off"} tone={i.encrypted ? "ok" : undefined} />
      </div>
      <div className="cols">
        <form className="surface form" onSubmit={(e) => { e.preventDefault(); act(async () => { inst.setData(await api("PATCH", base + "/config", { memory_mb: cfg.memory_mb, eviction_policy: cfg.eviction_policy, settings: { maxclients: cfg.maxclients } })); }); }}>
          <h2>Configuration</h2>
          <Field label="Memory (MB)"><input type="number" min={64} max={65536} step={64} value={cfg.memory_mb} onChange={(e) => setCfg({ ...cfg, memory_mb: Number(e.target.value) })} /></Field>
          <Field label="Eviction policy"><select value={cfg.eviction_policy} onChange={(e) => setCfg({ ...cfg, eviction_policy: e.target.value })}>{POLICIES.map((p) => <option key={p}>{p}</option>)}</select></Field>
          <Field label="Max clients" hint="Blank keeps the default."><input inputMode="numeric" pattern="[0-9]*" value={cfg.maxclients} onChange={(e) => setCfg({ ...cfg, maxclients: e.target.value })} /></Field>
          <button className="btn btn--primary">Save configuration</button>
        </form>
        <section className="surface form">
          <h2>ACL users</h2>
          <ul className="list">{acl.data?.acl_users.map((u) => (
            <li key={u.username}><span><strong>{u.username}</strong><code>{u.rules}</code></span>
              <Shredder label="Remove" itemName={u.username} onDelete={async () => { try { await api("DELETE", base + "/acl-users/" + u.username); return { ok: true, soft: false }; } catch (x) { return { ok: false, error: errText(x) }; } }} onSettled={acl.reload} />
            </li>))}
            {acl.data?.acl_users.length === 0 && <li className="empty">No ACL users yet.</li>}</ul>
          <form className="row" onSubmit={(e) => { e.preventDefault(); act(async () => { const r = await api<any>("POST", base + "/acl-users", aclForm.rules ? aclForm : { username: aclForm.username }); setSecret({ label: "Password for " + r.acl_user.username, value: r.password }); setAclForm({ username: "", rules: "" }); acl.reload(); }); }}>
            <input aria-label="Username" placeholder="username" required pattern="[a-z][a-z0-9_\-]{1,31}" value={aclForm.username} onChange={(e) => setAclForm({ ...aclForm, username: e.target.value })} />
            <input aria-label="Rules" placeholder="~* &* +@all -@dangerous" value={aclForm.rules} onChange={(e) => setAclForm({ ...aclForm, rules: e.target.value })} />
            <button className="btn">Add user</button>
          </form>
        </section>
      </div>
      <section className="surface form">
        <h2>Access keys</h2>
        <ul className="list">{keys.data?.keys.map((k) => (
          <li key={k.id}><span><code>{k.id}</code> · {k.scope === "ro" ? "read-only" : "read-write"} {k.prefix && <>· prefix <code>{k.prefix}</code></>} · expires {date(k.expires_at)}</span>
            <Shredder label="Revoke" itemName={k.id} onDelete={async () => { try { await api("DELETE", base + "/keys/" + k.id); return { ok: true, soft: false }; } catch (x) { return { ok: false, error: errText(x) }; } }} onSettled={keys.reload} />
          </li>))}
          {keys.data?.keys.length === 0 && <li className="empty">No keys yet.</li>}</ul>
        <form className="row" onSubmit={(e) => { e.preventDefault(); act(async () => { const r = await api<any>("POST", base + "/keys", keyForm); setSecret({ label: "Secret for " + r.key.id, value: r.secret }); keys.reload(); }); }}>
          <select aria-label="Scope" value={keyForm.scope} onChange={(e) => setKeyForm({ ...keyForm, scope: e.target.value })}><option value="ro">read-only</option><option value="rw">read-write</option></select>
          <input aria-label="Key prefix" placeholder="prefix, e.g. cache:" pattern="[A-Za-z0-9:_.\-]{0,64}" value={keyForm.prefix} onChange={(e) => setKeyForm({ ...keyForm, prefix: e.target.value })} />
          <input aria-label="Days valid" type="number" min={1} max={365} value={keyForm.ttl_days} onChange={(e) => setKeyForm({ ...keyForm, ttl_days: Number(e.target.value) })} />
          <button className="btn">Create key</button>
        </form>
      </section>
      <Connect base={base} users={acl.data?.acl_users.map((u) => u.username) ?? []} />
      <InstanceTools base={base} users={acl.data?.acl_users.map((u) => u.username) ?? []} />
      <Snapshots base={base} running={i.status === "running"} />
      <section className="surface form danger-zone">
        <h2>Delete instance</h2>
        <p className="muted">Deleting removes the instance, its ACL users and keys, and destroys its encryption key. This cannot be undone.</p>
        <Shredder itemName={i.name} onDelete={async () => { try { await api("DELETE", base + "?confirm=" + encodeURIComponent(i.name)); return { ok: true, soft: false }; } catch (x) { return { ok: false, error: errText(x) }; } }} onSettled={() => go("/app")} />
      </section>
    </>
  );
}

declare global { interface Window { Stripe?: any; CollectJS?: any } }

function loadScript(src: string, attrs: Record<string, string> = {}) {
  return new Promise<void>((res, rej) => {
    if (document.querySelector('script[src="' + src + '"]')) return res();
    const s = document.createElement("script");
    s.src = src; s.async = true;
    Object.entries(attrs).forEach(([k, v]) => s.setAttribute(k, v));
    s.onload = () => res(); s.onerror = () => rej(new Error("Could not load the payment form."));
    document.head.appendChild(s);
  });
}

export function Billing() {
  const cfg = useApi<BillingConfig>("/api/billing/config");
  const subs = useApi<{ subscriptions: { id: string; plan: string; status: string; gateway: string; coupon_code?: string; percent_off: number; created_at: number }[] }>("/api/user/subscriptions");
  const [plan, setPlan] = useState("standard");
  const [coupon, setCoupon] = useState("");
  const [preview, setPreview] = useState<{ valid: boolean; percent_off: number; skips_payment: boolean } | null>(null);
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState("");
  const [err, setErr] = useState("");
  const [elements, setElements] = useState<{ stripe: any; el: any } | null>(null);

  useEffect(() => {
    const code = coupon.trim();
    if (!code) { setPreview(null); return; }
    const t = setTimeout(() => { api<any>("POST", "/api/billing/coupon/preview", { code }).then(setPreview).catch(() => setPreview({ valid: false, percent_off: 0, skips_payment: false })); }, 350);
    return () => clearTimeout(t);
  }, [coupon]);

  const p = cfg.data?.plans.find((x) => x.plan === plan);
  const pct = preview?.valid ? preview.percent_off : 0;
  const body = { plan, coupon: preview?.valid ? coupon.trim() : "" };
  const done = (r: any) => { if (r.payment_required === false) { setMsg("Coupon applied: your " + plan + " plan is active. No card needed."); subs.reload(); return true; } return false; };

  async function checkout() {
    setBusy(true); setErr(""); setMsg("");
    try { const r = await api<any>("POST", "/api/billing/checkout", body); if (!done(r)) location.assign(r.checkout_url); }
    catch (x) { setErr(errText(x)); } finally { setBusy(false); }
  }
  async function payInPage() {
    setBusy(true); setErr(""); setMsg("");
    try {
      const r = await api<any>("POST", "/api/billing/payment-intent", body);
      if (done(r)) return;
      await loadScript("https://js.stripe.com/v3/");
      const stripe = window.Stripe(r.publishable_key);
      const els = stripe.elements({ clientSecret: r.client_secret });
      const el = els.create("payment");
      el.mount("#stripe-element");
      setElements({ stripe, el: els });
    } catch (x) { setErr(errText(x)); } finally { setBusy(false); }
  }
  async function confirmElements() {
    if (!elements) return;
    setBusy(true);
    const { error } = await elements.stripe.confirmPayment({ elements: elements.el, confirmParams: { return_url: location.origin + "/app/billing" } });
    if (error) setErr(error.message || "Payment failed.");
    setBusy(false);
  }
  async function payBackup() {
    setBusy(true); setErr(""); setMsg("");
    try {
      if (pct >= 100) { const r = await api<any>("POST", "/api/billing/checkout", body); done(r); return; }
      await loadScript("https://secure.nmi.com/token/Collect.js", { "data-tokenization-key": cfg.data?.nmi_tokenization_key ?? "" });
      window.CollectJS.configure({
        variant: "lightbox",
        callback: async (resp: { token: string }) => {
          try { await api("POST", "/api/billing/nmi/charge", { ...body, payment_token: resp.token }); setMsg("Payment received. Your plan is active."); subs.reload(); }
          catch (x) { setErr(errText(x)); }
        },
      });
      window.CollectJS.startPaymentRequest();
    } catch (x) { setErr(errText(x)); } finally { setBusy(false); }
  }

  return (
    <>
      <header className="dash__head"><div><h1>Billing</h1><p className="muted">Pick a plan. Card details go to our payment processor, never to us.</p></div></header>
      {cfg.error && <Notice kind="error">{cfg.error}</Notice>}
      {cfg.data && <PlanCards plans={cfg.data.plans} onPick={setPlan} current={plan} />}
      <section className="surface form checkout">
        <div className="grid2">
          <Field label="Coupon code" hint={preview ? (preview.valid ? (preview.skips_payment ? "100% off: activates immediately, no card needed." : preview.percent_off + "% off your first payment.") : "That code is not valid or has been used up.") : "Optional."}>
            <input value={coupon} onChange={(e) => setCoupon(e.target.value)} autoComplete="off" spellCheck={false} aria-invalid={preview ? !preview.valid : undefined} />
          </Field>
          <div className="summary">
            <span className="muted">Due today</span>
            <strong>{p ? money(discounted(p.price_cents, pct), p.currency) : "…"}</strong>
            {pct > 0 && p && <s className="muted">{money(p.price_cents, p.currency)}</s>}
          </div>
        </div>
        {err && <Notice kind="error">{err}</Notice>}
        {msg && <Notice kind="ok">{msg}</Notice>}
        <div className="row">
          {preview?.skips_payment
            ? <button className="btn btn--primary" disabled={busy} onClick={checkout}>Activate {plan} with coupon</button>
            : <>
              <button className="btn btn--primary" disabled={busy || !cfg.data?.stripe_enabled} onClick={checkout}>Continue to secure checkout</button>
              <button className="btn" disabled={busy || !cfg.data?.stripe_enabled} onClick={payInPage}>Pay on this page</button>
              {cfg.data?.backup_gateway === "nmi" && <button className="btn" disabled={busy} onClick={payBackup}>Pay with backup processor</button>}
            </>}
        </div>
        {!cfg.data?.stripe_enabled && !preview?.skips_payment && <p className="fine">Card payments are not configured on this server yet.</p>}
        <div id="stripe-element" />
        {elements && <button className="btn btn--primary" disabled={busy} onClick={confirmElements}>Pay now</button>}
      </section>
      <section className="surface form">
        <h2>Subscriptions</h2>
        <ul className="list">{subs.data?.subscriptions.map((s) => <li key={s.id}><span><strong>{s.plan}</strong> · <span className={"pill pill--" + (s.status === "active" ? "running" : "stopped")}>{s.status}</span> · {s.gateway}{s.coupon_code ? " · " + s.coupon_code + " (" + s.percent_off + "% off)" : ""}</span><span className="muted">{date(s.created_at)}</span></li>)}
          {subs.data?.subscriptions.length === 0 && <li className="empty">No subscriptions yet.</li>}</ul>
      </section>
    </>
  );
}

export function Account() {
  const { me, refresh } = useSession();
  const twofa = useApi<{ enabled: boolean; available: boolean }>("/api/account/2fa");
  const tokens = useApi<{ tokens: { id: string; name: string; created_at: number; expires_at: number }[] }>("/api/account/tokens");
  const [phone, setPhone] = useState(me?.user.phone ?? "");
  const [tokenName, setTokenName] = useState("cli");
  const [newToken, setNewToken] = useState("");
  const [err, setErr] = useState("");
  const [ok, setOk] = useState("");
  const act = async (fn: () => Promise<unknown>, done: string) => { setErr(""); setOk(""); try { await fn(); setOk(done); } catch (x) { setErr(errText(x)); } };
  if (!me) return null;
  return (
    <>
      <header className="dash__head"><div><h1>Account</h1><p className="muted">{me.user.email}{me.user.email_verified ? " · verified" : " · not verified"}</p></div></header>
      {err && <Notice kind="error">{err}</Notice>}
      {ok && <Notice kind="ok">{ok}</Notice>}
      <div className="cols">
        <section className="surface form">
          <h2>Two-factor sign-in</h2>
          <p className="muted">When on, each sign-in asks for a six-digit code we email to you. Off by default.</p>
          <label className="switch">
            <input type="checkbox" role="switch" checked={!!twofa.data?.enabled} disabled={!twofa.data || (!twofa.data.available && !twofa.data.enabled)}
              onChange={(e) => act(async () => { await api("PUT", "/api/account/2fa", { enabled: e.target.checked }); twofa.reload(); await refresh(); }, e.target.checked ? "Email two-factor is on." : "Email two-factor is off.")} />
            <span>Email two-factor</span>
          </label>
          {twofa.data && !twofa.data.available && <p className="fine">Email delivery is not configured on this server.</p>}
        </section>
        <section className="surface form">
          <h2>Text messages</h2>
          <label className="switch">
            <input type="checkbox" role="switch" checked={me.user.sms_consent}
              onChange={(e) => act(async () => { await api("PATCH", "/api/account/profile", { sms_consent: e.target.checked, phone: phone.trim() }); await refresh(); }, e.target.checked ? "Text messages are on." : "Text messages are off.")} />
            <span>Account and service texts</span>
          </label>
          <Field label="Mobile number" hint="Message and data rates may apply. Reply STOP to opt out. Consent is not a condition of purchase."><input type="tel" pattern="\+[1-9][0-9]{7,14}" value={phone} onChange={(e) => setPhone(e.target.value)} placeholder="+15555550100" /></Field>
        </section>
      </div>
      <section className="surface form">
        <h2>API tokens</h2>
        <p className="muted">For the CLI and the desktop app. A token is shown once; we keep only its hash.</p>
        {newToken && <Notice kind="ok">New token (copy it now): <code className="secret">{newToken}</code> <button className="link" onClick={() => setNewToken("")}>Done</button></Notice>}
        <ul className="list">{tokens.data?.tokens.map((t) => (
          <li key={t.id}><span><strong>{t.name}</strong> · created {date(t.created_at)} · expires {date(t.expires_at)}</span>
            <Shredder label="Revoke" itemName={t.name} onDelete={async () => { try { await api("DELETE", "/api/account/tokens/" + t.id); return { ok: true, soft: false }; } catch (x) { return { ok: false, error: errText(x) }; } }} onSettled={tokens.reload} />
          </li>))}
          {tokens.data?.tokens.length === 0 && <li className="empty">No tokens yet.</li>}</ul>
        <form className="row" onSubmit={(e) => { e.preventDefault(); act(async () => { const r = await api<any>("POST", "/api/account/tokens", { name: tokenName }); setNewToken(r.token); tokens.reload(); }, "Token created."); }}>
          <input aria-label="Token name" maxLength={64} required value={tokenName} onChange={(e) => setTokenName(e.target.value)} />
          <button className="btn">Create token</button>
        </form>
      </section>
    </>
  );
}

type Snippet = { client: string; language: string; title: string; install?: string; code: string };
type ConnectInfo = { endpoint: { host: string; port: number; tls: boolean; username?: string }; connection_string: string; password_env: string; snippets: Snippet[] };

function Copy({ text, label = "Copy" }: { text: string; label?: string }) {
  const [done, setDone] = useState(false);
  return <button type="button" className="link" onClick={async () => { try { await navigator.clipboard.writeText(text); setDone(true); setTimeout(() => setDone(false), 1500); } catch { /* clipboard unavailable */ } }}>{done ? "Copied" : label}</button>;
}

export function Connect({ base, users }: { base: string; users: string[] }) {
  const [user, setUser] = useState("");
  const sel = user && users.includes(user) ? user : "";
  // The users list is part of the path, so adding or removing an ACL user refetches.
  const info = useApi<ConnectInfo>(base + "/connect?v=" + encodeURIComponent(users.join(",")) + (sel ? "&user=" + encodeURIComponent(sel) : ""));
  const [tab, setTab] = useState("cmo-cli");
  const d = info.data;
  const s = d?.snippets.find((x) => x.client === tab) ?? d?.snippets[0];
  return (
    <section className="surface form connect">
      <div className="row row--between">
        <h2>Connect</h2>
        {users.length > 0 && <label className="row fine">ACL user <select aria-label="ACL user" value={sel} onChange={(e) => setUser(e.target.value)}><option value="">{users[0]}</option>{users.slice(1).map((u) => <option key={u}>{u}</option>)}<option value="default">default</option></select></label>}
      </div>
      {info.error && <Notice kind="error">{info.error}</Notice>}
      {d && s && <>
        <p className="muted">Works with any RESP-compatible client. {d.endpoint.tls ? "TLS is required." : "TLS is off for this deployment."} Passwords are never shown here: export <code>{d.password_env}</code> with the ACL user password you saved when you created it.</p>
        <div className="connstr"><code className="secret">{d.connection_string}</code><Copy text={d.connection_string} /></div>
        <nav className="pipeline tabs" role="tablist" aria-label="Client">
          {d.snippets.map((x) => <button key={x.client} role="tab" aria-selected={x.client === s.client} className={x.client === s.client ? "on" : ""} onClick={() => setTab(x.client)}>{x.title}</button>)}
        </nav>
        <div className="snippet" role="tabpanel">
          {s.install && <p className="fine">Install: <code>{s.install}</code></p>}
          <pre><code>{s.code}</code></pre>
          <Copy text={s.code} label="Copy snippet" />
        </div>
        <p className="fine">Check protocol parity from your machine: <code>cmo compat check --addr {d.endpoint.host}:{d.endpoint.port}{d.endpoint.tls ? " --tls" : ""} --user {d.endpoint.username || "default"}</code></p>
      </>}
    </section>
  );
}

type Snap = { id: string; status: string; detail?: string; requested_at: number; updated_at: number };

export function Snapshots({ base, running }: { base: string; running: boolean }) {
  const list = useApi<{ snapshots: Snap[] }>(base + "/snapshots");
  const [err, setErr] = useState("");
  const open = list.data?.snapshots.some((x) => x.status === "requested" || x.status === "started");
  return (
    <section className="surface form">
      <div className="row row--between">
        <h2>Snapshots</h2>
        <button className="btn" disabled={!running || open} title={!running ? "Start the instance to take a snapshot" : undefined}
          onClick={async () => { setErr(""); try { await api("POST", base + "/snapshots"); list.reload(); } catch (x) { setErr(errText(x)); } }}>{open ? "Snapshot in progress" : "Take snapshot"}</button>
      </div>
      <p className="muted">A snapshot asks the node to write a point-in-time save (BGSAVE). Status comes from the node, not from us guessing.</p>
      {(err || list.error) && <Notice kind="error">{err || list.error}</Notice>}
      <ul className="list">
        {list.data?.snapshots.map((x) => <li key={x.id}><span>{date(x.requested_at)} {x.detail && <small className="muted">· {x.detail}</small>}</span><span className={"pill pill--" + (x.status === "completed" ? "running" : x.status === "failed" ? "stopped" : "pending")}>{x.status}</span></li>)}
        {list.data?.snapshots.length === 0 && <li className="empty">No snapshots yet.</li>}
      </ul>
    </section>
  );
}

type Activity = { id: string; at: number; action: string; target?: string; result: string };
const ACTIVITY_GROUPS: [string, string][] = [["", "All"], ["auth.", "Sign-in"], ["instance.", "Instances"], ["memory.", "Memory"], ["account.", "Account"], ["billing.", "Billing"]];
const ACTIVITY_PAGE = 50;

export function Activity() {
  const [action, setAction] = useState("");
  const [rows, setRows] = useState<Activity[]>([]);
  const [more, setMore] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  async function load(reset: boolean) {
    setBusy(true); setErr("");
    try {
      const p = new URLSearchParams({ limit: String(ACTIVITY_PAGE) });
      if (action) p.set("action", action);
      if (!reset && rows.length) p.set("before", String(rows[rows.length - 1].at));
      const r = await api<{ entries: Activity[] }>("GET", "/api/account/activity?" + p.toString());
      const seen = new Set(rows.map((x) => x.id));
      const next = reset ? r.entries : [...rows, ...r.entries.filter((x) => !seen.has(x.id))];
      setMore(r.entries.length === ACTIVITY_PAGE && next.length > (reset ? 0 : rows.length));
      setRows(next);
    } catch (x) { setErr(errText(x)); } finally { setBusy(false); }
  }
  useEffect(() => { void load(true); }, [action]); // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <>
      <header className="dash__head"><div><h1>Activity</h1><p className="muted">Sign-ins and changes made on your account, newest first. Only you can see this. Secrets are never recorded.</p></div></header>
      <nav className="pipeline" aria-label="Filter activity">
        {ACTIVITY_GROUPS.map(([p, label]) => <button key={label} className={action === p ? "on" : ""} onClick={() => setAction(p)}>{label}</button>)}
      </nav>
      {err && <Notice kind="error">{err}</Notice>}
      <div className="table surface" role="table" aria-label="Your activity">
        <div className="tr th" role="row"><span>When</span><span>Action</span><span>Target</span><span>Result</span></div>
        {!busy && rows.length === 0 && <p className="empty">No activity in this view yet.</p>}
        {rows.map((e) => (
          <div key={e.id} className="tr" role="row">
            <span className="mono">{new Date(e.at * 1000).toLocaleString()}</span>
            <span><code>{e.action}</code></span>
            <span className="mono clip">{e.target || "—"}</span>
            <span><span className={"pill pill--" + (e.result === "ok" ? "running" : "stopped")}>{e.result}</span></span>
          </div>
        ))}
      </div>
      <div className="row row--center">
        {more && <button className="btn" disabled={busy} onClick={() => load(false)}>{busy ? "Loading…" : "Load older"}</button>}
        {!more && rows.length > 0 && <span className="fine">End of your activity for this view.</span>}
      </div>
    </>
  );
}
