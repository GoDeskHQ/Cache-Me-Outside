import { useState, type FormEvent } from "react";
import { CacheVaultHero3D } from "../components/CacheVaultHero3D";
import { api, type Me } from "../api";
import { Link, useRoute } from "../router";
import { useSession } from "../session";
import { Field, Notice, errText } from "../components/ui";

const PENDING = "cmo.verify";

function AuthCard({ title, sub, children }: { title: string; sub?: React.ReactNode; children: React.ReactNode }) {
  return (
    <section className="auth">
      <div className="auth__wall" aria-hidden="true">
        <div className="auth__scene">
          <div className="auth__glow" />
          <CacheVaultHero3D variant="backdrop" />
          <div className="auth__logo"><div className="auth__logo-art" /></div>
        </div>
        <div className="auth__frost" />
        <div className="auth__vignette" />
        <div className="auth__grain" />
      </div>
      <div className="auth__card"><h1>{title}</h1>{sub && <p className="muted">{sub}</p>}{children}</div>
    </section>
  );
}

export function Login() {
  const { signedIn } = useSession();
  const { go } = useRoute();
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [challenge, setChallenge] = useState("");
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true); setError("");
    try {
      if (!challenge) {
        const r = await api<any>("POST", "/api/auth/login", { email, password });
        if (r.two_factor_required) { setChallenge(r.challenge_id); return; }
        signedIn({ user: r.user, is_admin: false, csrf_token: r.csrf_token });
      } else {
        const r = await api<any>("POST", "/api/auth/login/2fa", { email, challenge_id: challenge, code: code.trim() });
        signedIn({ user: r.user, is_admin: false, csrf_token: r.csrf_token });
      }
      const me = await api<Me>("GET", "/api/account");
      signedIn(me);
      const next = typeof location !== "undefined" ? new URLSearchParams(location.search).get("next") : null;
      // Only same-site relative paths are honoured (no open redirect).
      if (next && next.startsWith("/") && !next.startsWith("//") && !next.includes("\\")) { location.assign(next); return; }
      go(me.is_admin ? "/admin" : "/app");
    } catch (err) { setError(errText(err)); } finally { setBusy(false); }
  }

  if (challenge) return (
    <AuthCard title="Check your email" sub={<>We sent a six-digit sign-in code to <strong>{email}</strong>. It expires in 10 minutes.</>}>
      <form onSubmit={submit} className="stack">
        {error && <Notice kind="error">{error}</Notice>}
        <Field label="Sign-in code"><input inputMode="numeric" autoComplete="one-time-code" pattern="[0-9]{6}" maxLength={6} required value={code} onChange={(e) => setCode(e.target.value)} className="code" autoFocus /></Field>
        <button className="btn btn--primary" disabled={busy}>{busy ? "Checking…" : "Verify and sign in"}</button>
        <button type="button" className="link" onClick={() => { setChallenge(""); setCode(""); }}>Use a different account</button>
      </form>
    </AuthCard>
  );
  return (
    <AuthCard title="Sign in" sub={<>New here? <Link to="/register">Create an account</Link></>}>
      <form onSubmit={submit} className="stack">
        {error && <Notice kind="error">{error}</Notice>}
        <Field label="Email"><input type="email" required autoComplete="email" value={email} onChange={(e) => setEmail(e.target.value)} /></Field>
        <Field label="Password"><input type="password" required autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} /></Field>
        <button className="btn btn--primary" disabled={busy}>{busy ? "Signing in…" : "Sign in"}</button>
        <Link to="/forgot" className="link">Forgot your password?</Link>
      </form>
    </AuthCard>
  );
}

export function Register() {
  const { go } = useRoute();
  const [f, setF] = useState({ email: "", password: "", sms_consent: false, phone: "" });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const set = (k: string, v: string | boolean) => setF((x) => ({ ...x, [k]: v }));
  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true); setError("");
    try {
      const body: any = { email: f.email, password: f.password, sms_consent: f.sms_consent };
      if (f.sms_consent) body.phone = f.phone.trim();
      const r = await api<any>("POST", "/api/auth/register", body);
      sessionStorage.setItem(PENDING, JSON.stringify({ email: r.user.email, id: r.verification_id }));
      go("/verify");
    } catch (err) { setError(errText(err)); } finally { setBusy(false); }
  }
  return (
    <AuthCard title="Create your account" sub={<>Already have one? <Link to="/login">Sign in</Link></>}>
      <form onSubmit={submit} className="stack">
        {error && <Notice kind="error">{error}</Notice>}
        <Field label="Email"><input type="email" required autoComplete="email" value={f.email} onChange={(e) => set("email", e.target.value)} /></Field>
        <Field label="Password" hint="At least 12 characters. A short sentence works well."><input type="password" required minLength={12} maxLength={256} autoComplete="new-password" value={f.password} onChange={(e) => set("password", e.target.value)} /></Field>
        <label className="check">
          <input type="checkbox" checked={f.sms_consent} onChange={(e) => set("sms_consent", e.target.checked)} />
          <span>Text me account and service notifications. Message frequency varies; message and data rates may apply. Reply STOP to opt out or HELP for help. Consent is not a condition of purchase. <Link to="/terms">SMS terms</Link> · <Link to="/privacy">Privacy</Link></span>
        </label>
        {f.sms_consent && <Field label="Mobile number" hint="International format, for example +15555550100."><input type="tel" required pattern="\+[1-9][0-9]{7,14}" autoComplete="tel" value={f.phone} onChange={(e) => set("phone", e.target.value)} /></Field>}
        <button className="btn btn--primary" disabled={busy}>{busy ? "Creating…" : "Create account"}</button>
        <p className="fine">By creating an account you agree to the <Link to="/terms">Terms</Link> and <Link to="/privacy">Privacy Policy</Link>.</p>
      </form>
    </AuthCard>
  );
}

export function Verify() {
  const { go } = useRoute();
  const pending = (() => { try { return JSON.parse(sessionStorage.getItem(PENDING) || "null"); } catch { return null; } })();
  const [email, setEmail] = useState<string>(pending?.email ?? "");
  const [id, setId] = useState<string>(pending?.id ?? "");
  const [code, setCode] = useState("");
  const [msg, setMsg] = useState("");
  const [error, setError] = useState("");
  async function submit(e: FormEvent) {
    e.preventDefault(); setError("");
    try {
      await api("POST", "/api/auth/verify-email", { email, verification_id: id, code: code.trim() });
      sessionStorage.removeItem(PENDING);
      go("/login");
    } catch (err) { setError(errText(err)); }
  }
  async function resend() {
    setError("");
    try { const r = await api<any>("POST", "/api/auth/resend-verification", { email }); if (r.verification_id) setId(r.verification_id); setMsg("If that address needs verifying, a new code is on its way."); }
    catch (err) { setError(errText(err)); }
  }
  return (
    <AuthCard title="Verify your email" sub="Enter the six-digit code we emailed you. Then sign in.">
      <form onSubmit={submit} className="stack">
        {error && <Notice kind="error">{error}</Notice>}
        {msg && <Notice kind="ok">{msg}</Notice>}
        <Field label="Email"><input type="email" required value={email} onChange={(e) => setEmail(e.target.value)} /></Field>
        <Field label="Verification code"><input inputMode="numeric" autoComplete="one-time-code" pattern="[0-9]{6}" maxLength={6} required className="code" value={code} onChange={(e) => setCode(e.target.value)} /></Field>
        <button className="btn btn--primary">Verify email</button>
        <button type="button" className="link" onClick={resend} disabled={!email}>Send a new code</button>
      </form>
    </AuthCard>
  );
}

export function Forgot() {
  const { go } = useRoute();
  const [email, setEmail] = useState("");
  const [sent, setSent] = useState(false);
  const [code, setCode] = useState("");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState(false);
  async function request(e: FormEvent) {
    e.preventDefault(); setBusy(true); setError("");
    try { await api("POST", "/api/auth/password/forgot", { email }); setSent(true); }
    catch (err) { setError(errText(err)); } finally { setBusy(false); }
  }
  async function reset(e: FormEvent) {
    e.preventDefault(); setBusy(true); setError("");
    try { await api("POST", "/api/auth/password/reset", { email, code: code.trim(), password }); setDone(true); }
    catch (err) { setError(errText(err)); } finally { setBusy(false); }
  }
  if (done) return (
    <AuthCard title="Password changed" sub="You were signed out everywhere. Sign in with your new password.">
      <button className="btn btn--primary" onClick={() => go("/login")}>Sign in</button>
    </AuthCard>
  );
  if (sent) return (
    <AuthCard title="Check your email" sub={<>If <strong>{email}</strong> has an account, we sent it a six-digit reset code. It expires in 10 minutes.</>}>
      <form onSubmit={reset} className="stack">
        {error && <Notice kind="error">{error}</Notice>}
        <Field label="Reset code"><input inputMode="numeric" autoComplete="one-time-code" pattern="[0-9]{6}" maxLength={6} required value={code} onChange={(e) => setCode(e.target.value)} className="code" autoFocus /></Field>
        <Field label="New password" hint="At least 12 characters."><input type="password" required minLength={12} autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} /></Field>
        <button className="btn btn--primary" disabled={busy}>{busy ? "Saving…" : "Set new password"}</button>
        <button type="button" className="link" onClick={() => { setSent(false); setCode(""); }}>Use a different email</button>
      </form>
    </AuthCard>
  );
  return (
    <AuthCard title="Reset your password" sub={<>Remembered it? <Link to="/login">Sign in</Link></>}>
      <form onSubmit={request} className="stack">
        {error && <Notice kind="error">{error}</Notice>}
        <Field label="Email"><input type="email" required autoComplete="email" value={email} onChange={(e) => setEmail(e.target.value)} /></Field>
        <button className="btn btn--primary" disabled={busy}>{busy ? "Sending…" : "Email me a reset code"}</button>
      </form>
    </AuthCard>
  );
}
