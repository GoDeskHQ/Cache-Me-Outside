import { useEffect, useState } from "react";
import { api, ApiError } from "../api";
import { Mark, Notice, errText } from "../components/ui";
import { useSession } from "../session";

type Info = { client: { id: string; name: string }; redirect_host: string; scopes: { scope: string; description: string }[]; user: { email: string } };

/** Cache Me Outside branded OAuth 2.0 / plugin "Authorize" consent page. */
export function Authorize() {
  const { loading } = useSession();
  const [info, setInfo] = useState<Info | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const search = typeof location !== "undefined" ? location.search : "";
  useEffect(() => {
    if (loading) return;
    const q = new URLSearchParams(search);
    if (!q.get("client_id") || !q.get("redirect_uri")) { setError("This authorization link is incomplete. Start again from the app that wants to connect."); return; }
    api<Info>("GET", "/api/oauth/authorize-info" + search).then(setInfo).catch((x) => {
      if (x instanceof ApiError && x.status === 401) {
        const next = "/oauth/authorize" + search;
        location.assign("/login?next=" + encodeURIComponent(next));
        return;
      }
      setError(errText(x));
    });
  }, [loading, search]);
  const decide = async (decision: "approve" | "deny") => {
    setBusy(true); setError("");
    const q = new URLSearchParams(search);
    try {
      const r = await api<{ redirect: string }>("POST", "/api/oauth/authorize", {
        response_type: q.get("response_type") ?? "", client_id: q.get("client_id") ?? "", redirect_uri: q.get("redirect_uri") ?? "",
        scope: q.get("scope") ?? "", state: q.get("state") ?? "", code_challenge: q.get("code_challenge") ?? "",
        code_challenge_method: q.get("code_challenge_method") ?? "", decision,
      });
      location.assign(r.redirect);
    } catch (x) { setError(errText(x)); setBusy(false); }
  };
  return (
    <section className="authorize" aria-labelledby="authorize-title">
      <div className="authorize__card cmo-glass">
        <div className="authorize__brand"><Mark size={32} /><span>Cache Me Outside</span></div>
        {error && <Notice kind="error">{error}</Notice>}
        {!info && !error && <p className="muted" role="status">Loading authorization request…</p>}
        {info && <>
          <h1 id="authorize-title">Authorize {info.client.name}</h1>
          <p className="muted"><strong>{info.client.name}</strong> wants to connect to your Cache Me Outside account (<strong>{info.user.email}</strong>). After you choose, you will return to <strong>{info.redirect_host}</strong>.</p>
          <p id="authorize-scopes-label" className="fine">This will allow {info.client.name} to:</p>
          <ul className="authorize__scopes" aria-labelledby="authorize-scopes-label">
            {info.scopes.map((s) => <li key={s.scope}><span aria-hidden="true">✓</span><span>{s.description || s.scope} <code className="fine">{s.scope}</code></span></li>)}
          </ul>
          <p className="fine">You can revoke this access at any time from Account → Connected apps.</p>
          <div className="authorize__actions">
            <button type="button" className="btn" disabled={busy} onClick={() => decide("deny")}>Deny</button>
            <button type="button" className="btn btn--primary" disabled={busy} onClick={() => decide("approve")} autoFocus>Authorize</button>
          </div>
        </>}
      </div>
    </section>
  );
}
