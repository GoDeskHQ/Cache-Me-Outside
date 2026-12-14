import { useEffect, useState } from "react";
import { Link, matchRoute, useRoute } from "./router";
import { useSession } from "./session";
import { Mark } from "./components/ui";
import { pageview } from "./beacon";
import { Contact, Landing, Legal, NotFound, Pricing, Security } from "./pages/public";
import { Forgot, Login, Register, Verify } from "./pages/auth";
import { Account, Billing, InstanceDetail, Instances, Activity } from "./pages/app";
import { Memory } from "./pages/memory";
import { Monitoring } from "./pages/monitoring";
import { Audit, CRM, Coupons, Heatmap, Ops } from "./pages/admin";

function ThemeToggle() {
  const [t, setT] = useState<string>(() => (typeof localStorage !== "undefined" && localStorage.getItem("cmo.theme")) || "auto");
  useEffect(() => {
    if (typeof document === "undefined") return;
    if (t === "auto") delete document.documentElement.dataset.theme; else document.documentElement.dataset.theme = t;
    try { localStorage.setItem("cmo.theme", t); } catch { /* private mode */ }
  }, [t]);
  const next = t === "auto" ? "dark" : t === "dark" ? "light" : "auto";
  return <button type="button" className="theme" onClick={() => setT(next)} aria-label={"Theme: " + t + ". Switch to " + next}>{t === "dark" ? "◐" : t === "light" ? "◑" : "◎"}</button>;
}

function PublicHeader() {
  const { me } = useSession();
  return (
    <header className="top">
      <Link to="/" className="brand"><Mark /><span>Cache Me Outside</span></Link>
      <nav aria-label="Main"><Link to="/pricing">Pricing</Link><Link to="/security">Security</Link><Link to="/contact">Contact</Link></nav>
      <div className="row"><ThemeToggle />{me ? <Link to={me.is_admin ? "/admin" : "/app"} className="btn btn--sm">Console</Link> : <><Link to="/login" className="navlink">Sign in</Link><Link to="/register" className="btn btn--sm btn--primary">Get started</Link></>}</div>
    </header>
  );
}

function Footer() {
  return (
    <footer className="foot">
      <div className="brand brand--quiet"><Mark size={24} /><span>Cache Me Outside</span></div>
      <nav aria-label="Legal"><Link to="/privacy">Privacy</Link><Link to="/terms">Terms</Link><Link to="/security">Security</Link><Link to="/contact">Contact</Link></nav>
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
            <Link to="/admin/ops">Platform</Link><Link to="/admin/heatmap">Heatmap</Link><Link to="/admin/crm">Leads</Link><Link to="/admin/coupons">Coupons</Link><Link to="/admin/audit">Audit log</Link>
            <p className="side__label">You</p><Link to="/app">Your console</Link>
          </> : <>
            <Link to="/app">Instances</Link><Link to="/app/memory">Memory</Link><Link to="/app/monitoring">Monitoring</Link><Link to="/app/billing">Billing</Link><Link to="/app/activity">Activity</Link><Link to="/app/account">Account</Link>
            {me.is_admin && <><p className="side__label">Admin</p><Link to="/admin">Admin dashboard</Link></>}
          </>}
        </nav>
        <div className="side__foot"><span className="fine">{me.user.email}</span><div className="row"><ThemeToggle /><button className="link" onClick={async () => { await signOut(); go("/"); }}>Sign out</button></div></div>
      </aside>
      <main className="dash__main" id="main">{children}</main>
    </div>
  );
}

export function App() {
  const { path } = useRoute();
  const r = matchRoute(path);
  useEffect(() => { pageview(path); if (typeof document !== "undefined") document.title = titleFor(r.name); }, [path]); // eslint-disable-line react-hooks/exhaustive-deps

  if (r.name.startsWith("/app")) {
    const page = r.name === "/app/instance" ? <InstanceDetail id={r.param!} /> : r.name === "/app/memory" ? <Memory /> : r.name === "/app/monitoring" ? <Monitoring /> : r.name === "/app/billing" ? <Billing /> : r.name === "/app/account" ? <Account /> : r.name === "/app/activity" ? <Activity /> : <Instances />;
    return <Console>{page}</Console>;
  }
  if (r.name.startsWith("/admin")) {
    const page = { "/admin/heatmap": <Heatmap />, "/admin/crm": <CRM />, "/admin/coupons": <Coupons />, "/admin/ops": <Ops />, "/admin/audit": <Audit /> }[r.name];
    return <Console admin>{page}</Console>;
  }
  const page = {
    "/": <Landing />, "/pricing": <Pricing />, "/contact": <Contact />, "/privacy": <Legal kind="privacy" />, "/terms": <Legal kind="terms" />,
    "/security": <Security />, "/login": <Login />, "/register": <Register />, "/verify": <Verify />, "/forgot": <Forgot />,
  }[r.name] ?? <NotFound />;
  return <div className="site"><a href="#main" className="skip">Skip to content</a><PublicHeader /><main id="main">{page}</main><Footer /></div>;
}

function titleFor(name: string) {
  const t: Record<string, string> = { "/": "Managed cache, kept on your desk", "/pricing": "Pricing", "/contact": "Contact", "/privacy": "Privacy", "/terms": "Terms", "/security": "Security", "/login": "Sign in", "/register": "Create account", "/verify": "Verify email", "/forgot": "Reset password", "404": "Page not found", "/admin/audit": "Audit log", "/app/memory": "Agent memory", "/app/monitoring": "Monitoring", "/app/activity": "Activity" };
  return (t[name] ?? "Console") + " · Cache Me Outside";
}
