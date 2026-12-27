import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { Link, useRoute } from "../router";

// Glassy Navigation Tabs V21 (sliding bottom underline) and the circular
// smoky-glass radial dial. Clean-room Cache Me Outside implementation.

export type GlassTab = { to: string; label: string; icon?: ReactNode; badge?: number };

function isActive(path: string, to: string) {
  if (to === "/app" || to === "/admin" || to === "/admin/ops") return path === to || (to === "/admin" && path === "/admin/ops");
  return path === to || path.startsWith(to + "/");
}

export function GlassTabs({ tabs, label, className = "" }: { tabs: GlassTab[]; label: string; className?: string }) {
  const { path } = useRoute();
  const list = useRef<HTMLDivElement>(null);
  const [bar, setBar] = useState<{ left: number; width: number } | null>(null);
  const idx = tabs.findIndex((t) => isActive(path, t.to));
  useLayoutEffect(() => {
    const el = list.current?.querySelectorAll<HTMLElement>("[data-tab]")[idx];
    if (el) setBar({ left: el.offsetLeft + el.offsetWidth / 2 - 12, width: 24 });
    else setBar(null);
  }, [idx, tabs.length, path]);
  const onKey = (e: KeyboardEvent<HTMLDivElement>) => {
    const items = Array.from(list.current?.querySelectorAll<HTMLElement>("[data-tab]") ?? []);
    const cur = items.indexOf(document.activeElement as HTMLElement);
    let next = -1;
    if (e.key === "ArrowRight") next = (cur + 1) % items.length;
    if (e.key === "ArrowLeft") next = (cur - 1 + items.length) % items.length;
    if (e.key === "Home") next = 0;
    if (e.key === "End") next = items.length - 1;
    if (next >= 0) { e.preventDefault(); items[next]?.focus(); }
  };
  return (
    <nav className={"glass-tabs " + className} aria-label={label}>
      <div className="glass-tabs__list" role="tablist" aria-label={label} ref={list} onKeyDown={onKey}>
        {tabs.map((t, i) => (
          <Link key={t.to} to={t.to} className={"glass-tabs__tab" + (i === idx ? " is-active" : "")}>
            <span data-tab="" className="glass-tabs__inner" aria-selected={i === idx} role="tab" tabIndex={i === idx || (idx < 0 && i === 0) ? 0 : -1}>
              {t.icon && <span className="glass-tabs__icon" aria-hidden="true">{t.icon}</span>}
              <span>{t.label}</span>
              {!!t.badge && t.badge > 0 && <span className="glass-tabs__dot" aria-label={t.badge + " new"} />}
            </span>
          </Link>
        ))}
        {bar && <span className="glass-tabs__underline" aria-hidden="true" style={{ transform: "translateX(" + bar.left + "px)", width: bar.width }} />}
      </div>
    </nav>
  );
}

export type DialItem = { to: string; label: string; glyph: string };

// Line-art glyphs drawn inline (no icon font, so nothing renders as a missing-glyph box).
const GLYPHS: Record<string, string> = {
  grid: "M4 4h6v6H4zM14 4h6v6h-6zM4 14h6v6H4zM14 14h6v6h-6z",
  memory: "M12 3l8 4.5v9L12 21l-8-4.5v-9zM12 12l8-4.5M12 12v9M12 12L4 7.5",
  pulse: "M3 12h4l2-6 4 12 2-6h6",
  card: "M3 6h18v12H3zM3 10h18M7 15h4",
  list: "M8 6h13M8 12h13M8 18h13M3.5 6h.01M3.5 12h.01M3.5 18h.01",
  user: "M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM4 21a8 8 0 0 1 16 0",
  heat: "M12 12m-2 0a2 2 0 1 0 4 0a2 2 0 1 0-4 0M12 12m-6 0a6 6 0 1 0 12 0a6 6 0 1 0-12 0M12 12m-9.5 0a9.5 9.5 0 1 0 19 0a9.5 9.5 0 1 0-19 0",
  mail: "M3 6h18v12H3zM3 7l9 6 9-6",
  tag: "M3 12V4h8l10 10-8 8zM7.5 8.5h.01",
  key: "M14 10a4 4 0 1 0-3.5 4L12 15.5 14 17l1.5-1.5L17 17l2-2-1.5-1.5L19 12a4 4 0 0 0-5-2z",
};
function Glyph({ name, size = 18 }: { name: string; size?: number }) {
  return <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d={GLYPHS[name] ?? GLYPHS.grid} /></svg>;
}

export function RadialDial({ items, label }: { items: DialItem[]; label: string }) {
  const { path, go } = useRoute();
  const found = items.findIndex((t) => isActive(path, t.to));
  const [sel, setSel] = useState(found < 0 ? 0 : found);
  useEffect(() => { if (found >= 0) setSel(found); }, [found]);
  const n = items.length;
  const angle = (360 / n) * sel;
  const onKey = (e: KeyboardEvent<HTMLDivElement>) => {
    let next = sel;
    if (e.key === "ArrowRight" || e.key === "ArrowDown") next = (sel + 1) % n;
    else if (e.key === "ArrowLeft" || e.key === "ArrowUp") next = (sel - 1 + n) % n;
    else if (e.key === "Home") next = 0;
    else if (e.key === "End") next = n - 1;
    else if (e.key === "Enter" || e.key === " ") { e.preventDefault(); go(items[sel].to); return; }
    else return;
    e.preventDefault();
    setSel(next);
    (e.currentTarget.querySelectorAll<HTMLElement>("[role=tab]")[next])?.focus();
  };
  const active = items[sel];
  return (
    <div className="radial" role="tablist" aria-label={label} aria-orientation="vertical" onKeyDown={onKey}>
      <svg className="radial__ring" viewBox="0 0 200 200" aria-hidden="true">
        <circle cx="100" cy="100" r="92" className="radial__outer" />
        <circle cx="100" cy="100" r="74" className="radial__track" />
        <circle cx="100" cy="100" r="74" className="radial__arc" style={{ transform: "rotate(" + (angle - 90) + "deg)" }} />
        <circle cx="100" cy="100" r="56" className="radial__hub" />
      </svg>
      {items.map((it, i) => {
        const a = ((360 / n) * i - 90) * (Math.PI / 180);
        const x = 50 + 41 * Math.cos(a), y = 50 + 41 * Math.sin(a);
        return (
          <button key={it.to} type="button" role="tab" aria-selected={i === sel} aria-label={it.label} tabIndex={i === sel ? 0 : -1}
            className={"radial__item" + (i === sel ? " is-active" : "")} style={{ left: x + "%", top: y + "%" }}
            onClick={() => { setSel(i); go(it.to); }}>
            <Glyph name={it.glyph} size={16} />
          </button>
        );
      })}
      <button type="button" className="radial__center" onClick={() => go(active.to)} aria-label={"Open " + active.label}>
        <span className="radial__glyph" aria-hidden="true" key={active.to}><Glyph name={active.glyph} size={26} /></span>
        <span className="radial__label">{active.label}</span>
      </button>
    </div>
  );
}
