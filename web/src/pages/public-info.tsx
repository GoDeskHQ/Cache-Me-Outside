import { useState, type FormEvent } from "react";
import { api, money, type BillingConfig, type Plan } from "../api";
import { Link } from "../router";
import { Field, Notice, errText, useApi } from "../components/ui";

const PLAN_COPY: Record<string, { mem: string; blurb: string; points: string[] }> = {
  starter: { mem: "256 MB", blurb: "One cache for a side project or a staging stack.", points: ["1 instance", "ACL users and scoped keys", "Daily metrics"] },
  standard: { mem: "2 GB", blurb: "Production caching for a single product team.", points: ["5 instances", "Encryption at rest", "Per-instance config and eviction"] },
  pro: { mem: "16 GB", blurb: "Several services, strict keys, and room to grow.", points: ["25 instances", "Priority support", "Everything in Standard"] },
};

export function PlanCards({ plans, onPick, current }: { plans: Plan[]; onPick?: (p: string) => void; current?: string }) {
  return (
    <div className="plans">
      {plans.map((p, i) => {
        const c = PLAN_COPY[p.plan] ?? { mem: "", blurb: "", points: [] };
        return (
          <article key={p.plan} className={"plan surface" + (i === 1 ? " plan--featured" : "") + (current === p.plan ? " plan--current" : "")}>
            <header><h2 className="plan__name">{p.plan[0].toUpperCase() + p.plan.slice(1)}</h2><span className="plan__mem">{c.mem}</span></header>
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

/** Plans embedded by cmod in the prerendered /pricing HTML, if present. */
export function prerenderedPlans(root: Element | null = typeof document === "undefined" ? null : document.getElementById("root")): Plan[] | null {
  const raw = root?.getAttribute("data-plans");
  if (!raw) return null;
  try {
    const plans = JSON.parse(raw);
    return Array.isArray(plans) && plans.length > 0 ? (plans as Plan[]) : null;
  } catch { return null; }
}

export function Pricing() {
  const { data, error } = useApi<BillingConfig>("/api/billing/config");
  // Start from the plans cmod embedded in the HTML so hydration matches the
  // prerendered cards; the API response replaces them once it arrives.
  const [initial] = useState<Plan[] | null>(() => prerenderedPlans());
  const plans = data?.plans ?? initial;
  return (
    <section className="page">
      <p className="eyebrow">Pricing</p>
      <h1>Pay for memory, not seats.</h1>
      <p className="lede">Every plan includes ACL users, scoped keys, metrics and the CLI. Coupon codes apply at checkout.</p>
      {error && <Notice kind="error">{error}</Notice>}
      {plans ? <PlanCards plans={plans} /> : !error && <p className="muted">Loading plans…</p>}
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

// Mirrors privacyDoc and termsDoc in internal/cmod/api/public.go, which cmod
// prerenders into /privacy and /terms. Rendering the same text up front keeps
// hydration identical to the HTML; the API copy refreshes it afterwards.
export type LegalDoc = { title: string; updated: string; sections: { heading: string; body: string }[] };
export const LEGAL_UPDATED = "2026-12-12";
export const LEGAL_DOCS: Record<"privacy" | "terms", LegalDoc> = {
  privacy: { title: "Privacy Policy", updated: LEGAL_UPDATED, sections: [
    { heading: "What we collect", body: "Account email, a password hash (never the password), billing status from our payment processor, and the configuration of the cache instances you create. If you opt in to text messages we store your phone number and the time and IP address of your consent." },
    { heading: "Payments", body: "Card details are entered on our payment processor's hosted pages or fields and never reach our servers." },
    { heading: "Analytics", body: "We record page views and click positions per page without cookies, IP addresses or user identifiers, and we honour Do Not Track and Global Privacy Control signals by recording nothing." },
    { heading: "Contact form", body: "Messages you send through the contact form are kept in our customer records so we can reply." },
    { heading: "Your choices", body: "You can change text-message consent, two-factor settings and API tokens from your account at any time, and ask us to delete your account and data." },
    { heading: "Security", body: "Report security issues as described in /.well-known/security.txt." },
  ] },
  terms: { title: "Terms of Service", updated: LEGAL_UPDATED, sections: [
    { heading: "Service", body: "Cache Me Outside provides managed RESP-compatible cache instances. You are responsible for the data you store and for keeping your credentials and API tokens secret." },
    { heading: "Acceptable use", body: "Do not use the service for unlawful content, to attack other systems, or to exceed your plan's resources on purpose." },
    { heading: "Billing", body: "Paid plans are billed through our payment processor. Coupons apply as stated when redeemed and may be limited in uses." },
    { heading: "SMS messaging terms", body: "Text messages are sent only if you opt in by checking the text-message consent box. Messages are account and service notifications; frequency varies. Message and data rates may apply. Reply STOP to opt out or HELP for help at any time. Consent is not a condition of purchase. We store your consent flag, its time and the IP address it came from, and we do not sell or share mobile numbers or consent data with third parties for marketing." },
    { heading: "Availability and liability", body: "The service is provided as is, to the extent the law allows, without guarantees beyond any written service level agreement." },
    { heading: "Changes", body: "We may update these terms; the date above shows the latest revision." },
  ] },
};

export function Legal({ kind }: { kind: "privacy" | "terms" }) {
  const { data, error } = useApi<LegalDoc>("/api/legal/" + kind);
  const doc = data ?? LEGAL_DOCS[kind];
  return (
    <article className="page narrow prose">
      {error && <Notice kind="error">{error}</Notice>}
      <h1>{doc.title}</h1><p className="muted">Last updated {doc.updated}</p>
      {doc.sections.map((s) => <section key={s.heading} id={s.heading.toLowerCase().replace(/[^a-z]+/g, "-")}><h2>{s.heading}</h2><p>{s.body}</p></section>)}
    </article>
  );
}

export function Cookies() {
  return (
    <article className="page narrow prose">
      <h1>Cookie Policy</h1>
      <p className="lede">Cache Me Outside keeps cookies to the minimum needed to run the service.</p>
      <h2>No tracking cookies</h2>
      <p>Our analytics record page views and click positions per page without cookies, IP addresses or user identifiers, and we honour Do Not Track and Global Privacy Control signals by recording nothing. We load no third-party advertising or tracking cookies.</p>
      <h2>Strictly necessary cookies</h2>
      <p>When you sign in, the console sets an HTTP-only, SameSite session cookie and uses a CSRF token to protect your account. These cookies are required for sign-in and security, are not used for advertising, and end when you sign out or the session expires.</p>
      <h2>Preferences stored in your browser</h2>
      <p>Your light, dark or automatic theme choice is saved in your browser's local storage on your device. It is not a cookie and is never sent to our servers.</p>
      <h2>Payments</h2>
      <p>Card details are entered on our payment processor's hosted checkout or fields. Any cookies set there are controlled by that processor and are used only to process the payment securely.</p>
      <h2>Managing cookies</h2>
      <p>You can clear or block cookies in your browser settings. Blocking the session cookie will sign you out of the console. See our <Link to="/privacy">Privacy Policy</Link> for more about the data we handle.</p>
    </article>
  );
}

// Dates these pages showed before the build-time prerender (PR #33) replaced
// the server text shell from internal/cmod/api/crawl.go (policyDoc).
export const PAGE_UPDATED = { security: "2026-12-12", about: "2026-12-21", trust: "2026-12-21" } as const;

function LastUpdated({ date }: { date: string }) {
  return <p className="muted">Last updated {date}</p>;
}

export function Security() {
  return (
    <article className="page narrow prose">
      <h1>Security</h1>
      <LastUpdated date={PAGE_UPDATED.security} />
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
      <LastUpdated date={PAGE_UPDATED.about} />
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
      <LastUpdated date={PAGE_UPDATED.trust} />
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
