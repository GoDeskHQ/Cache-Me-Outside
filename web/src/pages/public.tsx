import { useState, type FormEvent } from "react";
import { api, money, type BillingConfig, type Plan } from "../api";
import { Link } from "../router";
import { Field, Notice, errText, useApi } from "../components/ui";

const PLAN_COPY: Record<string, { mem: string; blurb: string; points: string[] }> = {
  starter: { mem: "256 MB", blurb: "One cache for a side project or a staging stack.", points: ["1 instance", "ACL users and scoped keys", "Daily metrics"] },
  standard: { mem: "2 GB", blurb: "Production caching for a single product team.", points: ["5 instances", "Encryption at rest", "Per-instance config and eviction"] },
  pro: { mem: "16 GB", blurb: "Several services, strict keys, and room to grow.", points: ["25 instances", "Priority support", "Everything in Standard"] },
};

export function Landing() {
  return (
    <>
      <section className="hero">
        <div className="hero__copy">
          <p className="eyebrow">Managed cache · RESP-compatible</p>
          <h1>The cache that stays on your desk.</h1>
          <p className="lede">Spin up a RESP-compatible cache instance in seconds, hand each service its own ACL user and scoped key, and watch memory and hit ratio from one console. Your data is encrypted at rest with keys you control.</p>
          <div className="row">
            <Link to="/register" className="btn btn--primary">Create an instance</Link>
            <Link to="/pricing" className="btn">See pricing</Link>
          </div>
        </div>
        <figure className="hero__card surface" aria-label="Example instance">
          <div className="term"><span className="dim">$</span> cmo instances create sessions --memory 512<br /><span className="ok">created</span> sessions · running · allkeys-lru<br /><span className="dim">$</span> cmo keys add sessions --scope ro --prefix cache:<br /><span className="ok">key-3f9a1c0e7b2d</span> · read-only · 90 days</div>
          <div className="hero__stats"><div><strong>0.4 ms</strong><span>p50 GET</span></div><div><strong>98.7%</strong><span>hit ratio</span></div><div><strong>512 MB</strong><span>maxmemory</span></div></div>
        </figure>
      </section>
      <section className="features">
        {[
          ["Per-service access", "ACL users and read-only or read-write keys limited to a key prefix, each with an expiry."],
          ["Encryption at rest", "Instances can be encrypted with keys held by the Encryptoglyph key service; we store only the reference."],
          ["Honest metrics", "Memory, keys, clients, ops per second and hit ratio per instance, from the console, the CLI or the API."],
          ["Your terms", "Eviction policy, memory and safe server settings are yours to change. Deletes always ask twice."],
        ].map(([h, p]) => <article key={h} className="feature"><h3>{h}</h3><p>{p}</p></article>)}
      </section>
      <section className="band surface">
        <div><h2>CLI and desktop app included</h2><p>Everything in the console is in the API. Create a token in Account settings and use it from the CLI or the desktop app.</p></div>
        <Link to="/contact" className="btn">Talk to us</Link>
      </section>
    </>
  );
}

export function PlanCards({ plans, onPick, current }: { plans: Plan[]; onPick?: (p: string) => void; current?: string }) {
  return (
    <div className="plans">
      {plans.map((p, i) => {
        const c = PLAN_COPY[p.plan] ?? { mem: "", blurb: "", points: [] };
        return (
          <article key={p.plan} className={"plan surface" + (i === 1 ? " plan--featured" : "") + (current === p.plan ? " plan--current" : "")}>
            <header><h3>{p.plan[0].toUpperCase() + p.plan.slice(1)}</h3><span className="plan__mem">{c.mem}</span></header>
            <p className="plan__price">{p.price_cents > 0 ? <>{money(p.price_cents, p.currency)}<small>/month</small></> : <small>Contact us</small>}</p>
            <p className="muted">{c.blurb}</p>
            <ul>{c.points.map((x) => <li key={x}>{x}</li>)}</ul>
            {onPick ? <button type="button" className={"btn" + (i === 1 ? " btn--primary" : "")} onClick={() => onPick(p.plan)} aria-pressed={current === p.plan}>{current === p.plan ? "Selected" : "Choose " + p.plan}</button>
              : <Link to={"/register?plan=" + p.plan} className={"btn" + (i === 1 ? " btn--primary" : "")}>Start with {p.plan}</Link>}
          </article>
        );
      })}
    </div>
  );
}

export function Pricing() {
  const { data, error } = useApi<BillingConfig>("/api/billing/config");
  return (
    <section className="page">
      <p className="eyebrow">Pricing</p>
      <h1>Pay for memory, not seats.</h1>
      <p className="lede">Every plan includes ACL users, scoped keys, metrics and the CLI. Coupon codes apply at checkout.</p>
      {error && <Notice kind="error">{error}</Notice>}
      {data ? <PlanCards plans={data.plans} /> : !error && <p className="muted">Loading plans…</p>}
    </section>
  );
}

export function Contact() {
  const [form, setForm] = useState({ name: "", email: "", company: "", message: "", sms_consent: false, website: "" });
  const [state, setState] = useState<"idle" | "sending" | "sent">("idle");
  const [error, setError] = useState("");
  const set = (k: string, v: string | boolean) => setForm((f) => ({ ...f, [k]: v }));
  async function submit(e: FormEvent) {
    e.preventDefault();
    setState("sending"); setError("");
    try { await api("POST", "/api/contact", form); setState("sent"); }
    catch (err) { setError(errText(err)); setState("idle"); }
  }
  if (state === "sent") return <section className="page narrow"><h1>Thanks, we have it.</h1><p className="lede">We reply to every message, usually within one business day.</p><Link to="/" className="btn">Back home</Link></section>;
  return (
    <section className="page narrow">
      <p className="eyebrow">Contact</p>
      <h1>Tell us what you are caching.</h1>
      <form className="form surface" onSubmit={submit}>
        {error && <Notice kind="error">{error}</Notice>}
        <div className="grid2">
          <Field label="Name"><input required maxLength={200} value={form.name} onChange={(e) => set("name", e.target.value)} autoComplete="name" /></Field>
          <Field label="Work email"><input required type="email" value={form.email} onChange={(e) => set("email", e.target.value)} autoComplete="email" /></Field>
        </div>
        <Field label="Company (optional)"><input maxLength={200} value={form.company} onChange={(e) => set("company", e.target.value)} autoComplete="organization" /></Field>
        <Field label="Message"><textarea required maxLength={5000} rows={5} value={form.message} onChange={(e) => set("message", e.target.value)} /></Field>
        <input className="hp" tabIndex={-1} autoComplete="off" aria-hidden="true" value={form.website} onChange={(e) => set("website", e.target.value)} name="website" />
        <label className="check"><input type="checkbox" checked={form.sms_consent} onChange={(e) => set("sms_consent", e.target.checked)} /> <span>I agree to receive text messages about my inquiry. Message and data rates may apply. Reply STOP to opt out. Consent is not a condition of purchase. See the <Link to="/terms">SMS terms</Link>.</span></label>
        <button className="btn btn--primary" disabled={state === "sending"}>{state === "sending" ? "Sending…" : "Send message"}</button>
      </form>
    </section>
  );
}

type Doc = { title: string; updated: string; sections: { heading: string; body: string }[] };
export function Legal({ kind }: { kind: "privacy" | "terms" }) {
  const { data, error } = useApi<Doc>("/api/legal/" + kind);
  return (
    <article className="page narrow prose">
      {error && <Notice kind="error">{error}</Notice>}
      {data && <>
        <h1>{data.title}</h1><p className="muted">Last updated {data.updated}</p>
        {data.sections.map((s) => <section key={s.heading} id={s.heading.toLowerCase().replace(/[^a-z]+/g, "-")}><h2>{s.heading}</h2><p>{s.body}</p></section>)}
      </>}
    </article>
  );
}

export function Security() {
  return (
    <article className="page narrow prose">
      <h1>Security</h1>
      <p className="lede">How we protect your account, your payments and your cached data.</p>
      <h2>Accounts</h2><p>Passwords are hashed with Argon2id. Browser sessions use HTTP-only cookies with CSRF protection, and API tokens for the CLI and desktop app are stored only as hashes. Email two-factor sign-in is available in Account settings.</p>
      <h2>Payments</h2><p>Card details go straight to our payment processor's hosted checkout or fields. They never touch our servers.</p>
      <h2>Your data</h2><p>Each instance gets its own ACL users and scoped keys, and can be encrypted at rest. Deleting an instance destroys its encryption key.</p>
      <h2>Reporting a vulnerability</h2><p>See <a href="/.well-known/security.txt">security.txt</a> for the contact address. Please give us a reasonable time to fix an issue before you disclose it.</p>
    </article>
  );
}


export function About() {
  return (
    <article className="page narrow prose">
      <h1>About Cache Me Outside</h1>
      <p className="lede">Managed and self-hostable in-memory caching built by GoDesk for teams that want speed without giving up control.</p>
      <h2>Built by GoDesk</h2>
      <p>Cache Me Outside gives engineering teams predictable RESP-compatible caching without surrendering control of their keys, infrastructure, or telemetry. Existing clients that speak the standard RESP wire protocol connect with zero code rewrites.</p>
      <h2>Designed for operators and developers</h2>
      <p>Every capability in the browser console is available through the headless <code>cmo</code> CLI, the desktop app, and the authenticated REST API. Inspect live metrics, slowlogs, and memory usage directly, or connect Prometheus and Grafana.</p>
      <h2>Security and isolation first</h2>
      <p>Instances use per-service ACL users, prefix-scoped keys with expiration, and optional encryption at rest backed by Encryptoglyph. Destructive actions always require explicit confirmation.</p>
      <h2>Get in touch</h2>
      <p>Questions about plans, self-hosted deployments, or hypervisor integrations can be sent through our <Link to="/contact">contact page</Link>, or see <a href="/.well-known/security.txt">security.txt</a> for security inquiries.</p>
    </article>
  );
}

export function Trust() {
  return (
    <article className="page narrow prose">
      <h1>Trust &amp; Compliance</h1>
      <p className="lede">Security controls, key custody, privacy posture, and operational transparency across Cache Me Outside.</p>
      <h2>Encryption and key custody</h2>
      <p>All browser and API traffic is protected by TLS with HSTS. Cache instances support encryption at rest with key references managed through Encryptoglyph; deleting an instance destroys its key reference.</p>
      <h2>Authentication and access control</h2>
      <p>Account passwords are stored using Argon2id. Browser sessions use HTTP-only, SameSite cookies with CSRF protection, and CLI or desktop API tokens are stored only as one-way hashes. Email two-factor sign-in is available for every account.</p>
      <h2>Privacy-respecting telemetry</h2>
      <p>Public pages use cookieless, IP-free aggregate analytics that respect Do Not Track (DNT) and Global Privacy Control (GPC) headers. No third-party ad trackers are loaded.</p>
      <h2>Auditability and operational controls</h2>
      <p>Administrative actions, key lifecycle events, and snapshot requests are recorded in an immutable audit log. Payment card handling is delegated to hosted payment processor fields so card data never touches our servers.</p>
      <h2>Vulnerability disclosure</h2>
      <p>Security researchers can reach us using the contact details published at <a href="/.well-known/security.txt">/.well-known/security.txt</a>. Also review our <Link to="/security">Security</Link>, <Link to="/privacy">Privacy Policy</Link>, and <Link to="/terms">Terms of Service</Link> pages.</p>
    </article>
  );
}

export function NotFound() {
  return (
    <section className="nf">
      <picture>
        <source srcSet="/brand/cmo-404-animated-dark.svg" media="(prefers-color-scheme: dark)" />
        <img src="/brand/cmo-404-animated-light.svg" width={600} height={380} decoding="async" alt="404: cache miss. This page is outside the cache." />
      </picture>
      <h1>Page not found</h1>
      <p className="muted">This page is outside the cache. It may have moved, or the link may be wrong.</p>
      <div className="row center"><Link to="/" className="btn btn--primary">Back home</Link><Link to="/app" className="btn">Open the console</Link></div>
    </section>
  );
}
