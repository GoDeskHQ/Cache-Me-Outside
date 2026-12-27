import { createContext, useContext, useEffect, useState, type MouseEvent, type ReactNode } from "react";

const Ctx = createContext<{ path: string; go: (to: string) => void }>({ path: "/", go: () => {} });

export function Router({ initial, children }: { initial?: string; children: ReactNode }) {
  const [path, setPath] = useState(initial ?? (typeof location === "undefined" ? "/" : location.pathname));
  useEffect(() => {
    const on = () => setPath(location.pathname);
    addEventListener("popstate", on);
    return () => removeEventListener("popstate", on);
  }, []);
  const go = (to: string) => {
    if (typeof history !== "undefined") history.pushState(null, "", to);
    setPath(to.split("?")[0]);
    if (typeof scrollTo === "function") try { scrollTo(0, 0); } catch { /* jsdom */ }
  };
  return <Ctx.Provider value={{ path, go }}>{children}</Ctx.Provider>;
}

export const useRoute = () => useContext(Ctx);

export function Link({ to, children, className }: { to: string; children: ReactNode; className?: string }) {
  const { go, path } = useRoute();
  const click = (e: MouseEvent) => {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return;
    e.preventDefault();
    go(to);
  };
  const active = to === "/" ? path === "/" : path === to || path.startsWith(to + "/");
  return <a href={to} onClick={click} className={className} aria-current={active ? "page" : undefined}>{children}</a>;
}

/** Routes the server also knows (others get a real 404 status). */
export const PUBLIC_ROUTES = ["/", "/pricing", "/about", "/trust", "/contact", "/privacy", "/terms", "/cookies", "/security"];
export const AUTH_ROUTES = ["/login", "/register", "/verify", "/forgot"];

export function matchRoute(path: string): { name: string; param?: string } {
  const p = path.replace(/\/+$/, "") || "/";
  if (PUBLIC_ROUTES.includes(p) || AUTH_ROUTES.includes(p)) return { name: p };
  if (p === "/app") return { name: "/app" };
  if (p === "/oauth/authorize") return { name: p };
  const inst = p.match(/^\/app\/instances\/([a-f0-9]{32})$/);
  if (inst) return { name: "/app/instance", param: inst[1] };
  if (["/app/billing", "/app/account", "/app/memory", "/app/monitoring", "/app/activity"].includes(p)) return { name: p };
  if (p === "/admin" || ["/admin/heatmap", "/admin/crm", "/admin/coupons", "/admin/ops", "/admin/audit", "/admin/tokens"].includes(p)) return { name: p === "/admin" ? "/admin/ops" : p };
  return { name: "404" };
}
