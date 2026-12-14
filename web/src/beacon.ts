// Privacy-respecting analytics: page views and click positions on public pages
// only. No cookies, no identifiers; Do Not Track and Global Privacy Control
// switch it off entirely.
import { PUBLIC_ROUTES } from "./router";

// index.html loads /traffic.js, which records the same events; when it is
// present the bundle does not record them again.
export function externalBeacon(doc: { querySelector(sel: string): unknown } | undefined = typeof document === "undefined" ? undefined : document): boolean {
  return !!doc && !!doc.querySelector('script[src="/traffic.js"]');
}

export function trackingAllowed(nav: { doNotTrack?: string | null; globalPrivacyControl?: boolean } = navigator as any): boolean {
  return !(nav.doNotTrack === "1" || nav.globalPrivacyControl === true);
}

export function clickPoint(pageX: number, pageY: number, docW: number, docH: number) {
  const clamp = (n: number) => Math.max(0, Math.min(1000, Math.round(n)));
  return { x: clamp((pageX / Math.max(docW, 1)) * 1000), y: clamp((pageY / Math.max(docH, 1)) * 1000) };
}

function send(body: object) {
  try {
    void fetch("/api/analytics/event", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body), keepalive: true, credentials: "omit" }).catch(() => {});
  } catch { /* never break the page */ }
}

const isPublic = (p: string) => PUBLIC_ROUTES.includes(p);

export function pageview(path: string) {
  if (externalBeacon() || !trackingAllowed() || !isPublic(path)) return;
  send({ kind: "pageview", path, vw: innerWidth, vh: innerHeight });
}

let installed = false;
export function installClickBeacon() {
  if (installed || typeof document === "undefined") return;
  installed = true;
  document.addEventListener("click", (e) => {
    const path = location.pathname;
    if (externalBeacon() || !trackingAllowed() || !isPublic(path)) return;
    const d = document.documentElement;
    const pt = clickPoint(e.pageX, e.pageY, d.scrollWidth, d.scrollHeight);
    send({ kind: "click", path, vw: innerWidth, vh: innerHeight, ...pt });
  }, { passive: true });
}
