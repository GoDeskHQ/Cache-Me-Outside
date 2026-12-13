import { createContext, useContext, useEffect, useState, type ReactNode } from "react";
import { api, setCsrf, type Me } from "./api";

type S = { me: Me | null; loading: boolean; refresh: () => Promise<void>; signedIn: (m: Me) => void; signOut: () => Promise<void> };
const Ctx = createContext<S>({ me: null, loading: false, refresh: async () => {}, signedIn: () => {}, signOut: async () => {} });

export function SessionProvider({ children, initial }: { children: ReactNode; initial?: Me | null }) {
  const [me, setMe] = useState<Me | null>(initial ?? null);
  const [loading, setLoading] = useState(initial === undefined);
  const refresh = async () => {
    // /api/session answers 200 when signed out, so anonymous visits log no errors.
    try {
      const m = await api<Me & { authenticated: boolean }>("GET", "/api/session");
      if (m.authenticated) { setCsrf(m.csrf_token); setMe(m); } else { setCsrf(""); setMe(null); }
    }
    catch { setMe(null); }
    finally { setLoading(false); }
  };
  useEffect(() => { if (initial === undefined) void refresh(); }, []); // eslint-disable-line react-hooks/exhaustive-deps
  const signedIn = (m: Me) => { setCsrf(m.csrf_token); setMe(m); };
  const signOut = async () => { try { await api("POST", "/api/auth/logout"); } finally { setCsrf(""); setMe(null); } };
  return <Ctx.Provider value={{ me, loading, refresh, signedIn, signOut }}>{children}</Ctx.Provider>;
}
export const useSession = () => useContext(Ctx);
