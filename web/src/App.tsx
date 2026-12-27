import { Suspense, lazy, useEffect, useState } from "react";
import { Link, matchRoute, useRoute } from "./router";
import { useSession } from "./session";
import { Mark } from "./components/ui";
import { GlassTabs, RadialDial } from "./components/GlassNav";
import { pageview } from "./beacon";
import { Landing, NotFound } from "./pages/public";
import { About, Contact, Cookies, Legal, Pricing, Security, Trust } from "./pages/public-info";

// Public info pages ship in the entry bundle: cmod prerenders them into the
// HTML and the client hydrates that markup, so they must render synchronously
// (a lazy chunk would suspend to the "Loading…" fallback and repaint).
const PublicInfo = { Pricing, About, Trust, Contact, Legal, Security, Cookies };

const Authorize = lazy(() => import("./pages/authorize").then((m) => ({ default: m.Authorize })));
const AdminTokensPage = lazy(() => import("./pages/access").then((m) => ({ default: m.AdminTokens })));
const AuthPages = {
  Login: lazy(() => import("./pages/auth").then((m) => ({ default: m.Login }))),
  Register: lazy(() => import("./pages/auth").then((m) => ({ default: m.Register }))),
  Verify: lazy(() => import("./pages/auth").then((m) => ({ default: m.Verify }))),
  Forgot: lazy(() => import("./pages/auth").then((m) => ({ default: m.Forgot }))),
};
const AppPages = {
  Instances: lazy(() => import("./pages/app").then((m) => ({ default: m.Instances }))),
  InstanceDetail: lazy(() => import("./pages/app").then((m) => ({ default: m.InstanceDetail }))),
  Billing: lazy(() => import("./pages/app").then((m) => ({ default: m.Billing }))),
  Account: lazy(() => import("./pages/app").then((m) => ({ default: m.Account }))),
  Activity: lazy(() => import("./pages/app").then((m) => ({ default: m.Activity }))),
  Memory: lazy(() => import("./pages/memory").then((m) => ({ default: m.Memory }))),
  Monitoring: lazy(() => import("./pages/monitoring").then((m) => ({ default: m.Monitoring }))),
};
const AdminPages = {
  Ops: lazy(() => import("./pages/admin").then((m) => ({ default: m.Ops }))),
  Heatmap: lazy(() => import("./pages/admin").then((m) => ({ default: m.Heatmap }))),
  CRM: lazy(() => import("./pages/admin").then((m) => ({ default: m.CRM }))),
  Coupons: lazy(() => import("./pages/admin").then((m) => ({ default: m.Coupons }))),
  Audit: lazy(() => import("./pages/admin").then((m) => ({ default: m.Audit }))),
};

function ThemeToggle() {
  // Start from "auto" on both the prerendered server HTML and the first client
  // render so hydration matches, then adopt the saved choice after mount.
  const [t, setT] = useState<string>("auto");
  const [ready, setReady] = useState(false);
  useEffect(() => {
    let saved = "auto";
    try { saved = localStorage.getItem("cmo.theme") || "auto"; } catch { /* private mode */ }
    if (saved !== "auto") setT(saved);
    setReady(true);
  }, []);
  useEffect(() => {
    if (!ready || typeof document === "undefined") return;
    if (t === "auto") delete document.documentElement.dataset.theme; else document.documentElement.dataset.theme = t;
    try { localStorage.setItem("cmo.theme", t); } catch { /* private mode */ }
  }, [t, ready]);
  const next = t === "auto" ? "dark" : t === "dark" ? "light" : "auto";
  return <button type="button" className="theme" onClick={() => setT(next)} aria-label={"Theme: " + t + ". Switch to " + next}>{t === "dark" ? "◐" : t === "light" ? "◑" : "◎"}</button>;
}

function PublicHeader() {
  const { me } = useSession();
  return (
    <header className="top">
      <Link to="/" className="brand"><Mark /><span>Cache Me Outside</span></Link>
      <GlassTabs label="Main" tabs={[{ to: "/pricing", label: "Pricing" }, { to: "/about", label: "About" }, { to: "/trust", label: "Trust" }, { to: "/security", label: "Security" }, { to: "/contact", label: "Contact" }]} />
      <div className="row"><ThemeToggle />{me ? <Link to={me.is_admin ? "/admin" : "/app"} className="btn btn--sm">Console</Link> : <><Link to="/login" className="navlink">Sign in</Link><Link to="/register" className="btn btn--sm btn--primary">Get started</Link></>}</div>
    </header>
  );
}

function Footer() {
  return (
    <footer className="foot">
      <div className="brand brand--quiet"><Mark size={24} /><span>Cache Me Outside</span></div>
      <nav aria-label="Legal"><Link to="/about">About</Link><Link to="/trust">Trust</Link><Link to="/privacy">Privacy</Link><Link to="/terms">Terms</Link><Link to="/cookies">Cookies</Link><Link to="/security">Security</Link><Link to="/contact">Contact</Link></nav>
      <p className="fine">© {new Date().getFullYear()} Cache Me Outside</p>
    </footer>
  );
}

function Console({ admin, children }: { admin?: boolean; children: React.ReactNode }) {
  const { me, loading, signOut } = useSession();
  const { go } = useRoute();
  useEffect(() => { if (!loading && !me) go("/login"); }, [loading, me]); // eslint-disable-line react-hooks/exhaustive-deps
  if (loading || !me) return <div className="center-screen muted">Loading…</div>;
  if (admin && !me.is_admin) return <div className="dash dash--solo"><main className="dash__main"><h1>Admins only</h1><p className="muted">This area is for platform administrators.</p><Link to="/app" className="btn">Go to your console</Link></main></div>;
  return (
    <div className="dash">
      <aside className="side">
        <Link to="/" className="brand"><Mark size={28} /><span>Cache Me Outside</span></Link>
        <nav aria-label="Console">
          {admin ? <>
            <p className="side__label">Admin</p>
            <Link to="/admin/ops">Platform</Link><Link to="/admin/heatmap">Heatmap</Link><Link to="/admin/crm">Leads</Link><Link to="/admin/coupons">Coupons</Link><Link to="/admin/audit">Audit log</Link><Link to="/admin/tokens">API tokens</Link>
            <p className="side__label">You</p><Link to="/app">Your console</Link>
          </> : <>
            <Link to="/app">Instances</Link><Link to="/app/memory">Memory</Link><Link to="/app/monitoring">Monitoring</Link><Link to="/app/billing">Billing</Link><Link to="/app/activity">Activity</Link><Link to="/app/account">Account</Link>
            {me.is_admin && <><p className="side__label">Admin</p><Link to="/admin">Admin dashboard</Link></>}
          </>}
        </nav>
        <div className="radial-wrap"><RadialDial label={admin ? "Admin quick switch" : "Console quick switch"} items={admin
          ? [{ to: "/admin/ops", label: "Platform", glyph: "grid" }, { to: "/admin/heatmap", label: "Heatmap", glyph: "heat" }, { to: "/admin/crm", label: "Leads", glyph: "mail" }, { to: "/admin/coupons", label: "Coupons", glyph: "tag" }, { to: "/admin/audit", label: "Audit", glyph: "list" }, { to: "/admin/tokens", label: "Tokens", glyph: "key" }]
          : [{ to: "/app", label: "Instances", glyph: "grid" }, { to: "/app/memory", label: "Memory", glyph: "memory" }, { to: "/app/monitoring", label: "Monitoring", glyph: "pulse" }, { to: "/app/billing", label: "Billing", glyph: "card" }, { to: "/app/activity", label: "Activity", glyph: "list" }, { to: "/app/account", label: "Account", glyph: "user" }]} /></div>
        <div className="side__foot"><span className="fine">{me.user.email}</span><div className="row"><ThemeToggle /><button className="link" onClick={async () => { await signOut(); go("/"); }}>Sign out</button></div></div>
      </aside>
      <main className="dash__main" id="main">
        <GlassTabs className="console-tabs" label={admin ? "Admin sections" : "Console sections"} tabs={admin
          ? [{ to: "/admin/ops", label: "Platform" }, { to: "/admin/heatmap", label: "Heatmap" }, { to: "/admin/crm", label: "Leads" }, { to: "/admin/coupons", label: "Coupons" }, { to: "/admin/audit", label: "Audit log" }, { to: "/admin/tokens", label: "API tokens" }]
          : [{ to: "/app", label: "Instances" }, { to: "/app/memory", label: "Memory" }, { to: "/app/monitoring", label: "Monitoring" }, { to: "/app/billing", label: "Billing" }, { to: "/app/activity", label: "Activity" }, { to: "/app/account", label: "Account" }]} />
        <Suspense fallback={<div className="center-screen muted">Loading…</div>}>{children}</Suspense></main>
    </div>
  );
}

export function App() {
  const { path } = useRoute();
  const r = matchRoute(path);
  useEffect(() => {
    pageview(path);
    if (typeof document !== "undefined") {
      document.title = titleFor(r.name);
      const desc = descriptionFor(r.name);
      const el = document.querySelector('meta[name="description"]');
      if (el && desc) el.setAttribute("content", desc);
    }
  }, [path]); // eslint-disable-line react-hooks/exhaustive-deps

  if (r.name.startsWith("/app")) {
    const page = r.name === "/app/instance" ? <AppPages.InstanceDetail id={r.param!} />
      : r.name === "/app/memory" ? <AppPages.Memory />
      : r.name === "/app/monitoring" ? <AppPages.Monitoring />
      : r.name === "/app/billing" ? <AppPages.Billing />
      : r.name === "/app/account" ? <AppPages.Account />
      : r.name === "/app/activity" ? <AppPages.Activity />
      : <AppPages.Instances />;
    return <Console>{page}</Console>;
  }
  if (r.name.startsWith("/admin")) {
    const page = {
      "/admin/heatmap": <AdminPages.Heatmap />,
      "/admin/crm": <AdminPages.CRM />,
      "/admin/coupons": <AdminPages.Coupons />,
      "/admin/ops": <AdminPages.Ops />,
      "/admin/audit": <AdminPages.Audit />,
      "/admin/tokens": <AdminTokensPage />,
    }[r.name];
    return <Console admin>{page}</Console>;
  }
  const page = {
    "/": <Landing />,
    "/pricing": <PublicInfo.Pricing />,
    "/about": <PublicInfo.About />,
    "/trust": <PublicInfo.Trust />,
    "/contact": <PublicInfo.Contact />,
    "/privacy": <PublicInfo.Legal kind="privacy" />,
    "/cookies": <PublicInfo.Cookies />,
    "/terms": <PublicInfo.Legal kind="terms" />,
    "/security": <PublicInfo.Security />,
    "/oauth/authorize": <Suspense fallback={<div className="center-screen muted">Loading…</div>}><Authorize /></Suspense>,
    "/login": <Suspense fallback={<div className="center-screen muted">Loading…</div>}><AuthPages.Login /></Suspense>,
    "/register": <Suspense fallback={<div className="center-screen muted">Loading…</div>}><AuthPages.Register /></Suspense>,
    "/verify": <Suspense fallback={<div className="center-screen muted">Loading…</div>}><AuthPages.Verify /></Suspense>,
    "/forgot": <Suspense fallback={<div className="center-screen muted">Loading…</div>}><AuthPages.Forgot /></Suspense>,
  }[r.name] ?? <NotFound />;
  return <div className="site"><a href="#main" className="skip">Skip to content</a><PublicHeader /><main id="main"><Suspense fallback={<div className="center-screen muted">Loading…</div>}>{page}</Suspense></main><Footer /></div>;
}

function titleFor(name: string) {
  const t: Record<string, string> = {
    "/": "Managed cache, kept on your desk",
    "/pricing": "Pricing",
    "/about": "About",
    "/trust": "Trust & Compliance",
    "/contact": "Contact",
    "/privacy": "Privacy",
    "/terms": "Terms",
    "/cookies": "Cookies",
    "/security": "Security",
    "/login": "Sign in",
    "/register": "Create account",
    "/verify": "Verify email",
    "/forgot": "Reset password",
    "404": "Page not found",
    "/admin/audit": "Audit log",
    "/app/memory": "Agent memory",
    "/app/monitoring": "Monitoring",
    "/app/activity": "Activity",
  };
  return (t[name] ?? "Console") + " · Cache Me Outside";
}

function descriptionFor(name: string) {
  const d: Record<string, string> = {
    "/": "Managed RESP-compatible cache instances with ACL users, scoped keys, Prometheus and Grafana metrics, and encryption at rest.",
    "/pricing": "Simple monthly pricing for Starter, Standard, and Pro managed RESP-compatible cache instances with ACL users and encryption at rest.",
    "/about": "Learn how GoDesk builds Cache Me Outside: managed and self-hostable RESP-compatible caching with headless CLI, desktop app, and strict key isolation.",
    "/trust": "Security controls, encryption at rest, Argon2id authentication, zero-cookie analytics, and auditability for Cache Me Outside.",
    "/security": "How Cache Me Outside protects accounts, payments, and instance data, plus vulnerability disclosure details.",
    "/privacy": "What data Cache Me Outside collects, how zero-cookie analytics respect DNT and GPC, and how to manage or delete your account.",
    "/terms": "Terms of service, acceptable use, billing, and SMS notification terms for Cache Me Outside.",
    "/cookies": "How Cache Me Outside uses strictly necessary cookies and why its analytics set no cookies at all.",
    "/contact": "Contact the GoDesk team about Cache Me Outside plans, self-hosted deployments, or custom memory allocations.",
  };
  return d[name] ?? "";
}
