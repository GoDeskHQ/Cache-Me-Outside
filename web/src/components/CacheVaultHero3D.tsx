import { Component, Suspense, lazy, useEffect, useRef, useState, type ReactNode } from "react";

const LazyCacheVaultScene = lazy(() => import("./CacheVaultScene"));

export interface CacheVaultHero3DProps {
  variant?: "hero" | "backdrop";
}

function prefersReducedMotion(): boolean {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") return true;
  return window.matchMedia("(prefers-reduced-motion: reduce)").matches;
}

/** Phones, touch-first and low-core devices keep the static poster and never download the Three.js bundle. */
export function liteDevice(): boolean {
  if (typeof window === "undefined") return true;
  const mm = (q: string) => typeof window.matchMedia === "function" && window.matchMedia(q).matches;
  const narrow = window.innerWidth < 768 || mm("(max-width: 767px)");
  const coarse = mm("(pointer: coarse)");
  const lowCore = typeof navigator !== "undefined" && (navigator.hardwareConcurrency || 8) <= 4;
  return narrow || coarse || lowCore;
}

function hasWebGL(): boolean {
  if (typeof document === "undefined" || typeof navigator === "undefined" || /jsdom/i.test(navigator.userAgent)) return false;
  if (typeof window === "undefined" || typeof window.WebGLRenderingContext === "undefined") return false;
  try {
    const canvas = document.createElement("canvas");
    return Boolean(canvas.getContext("webgl2") || canvas.getContext("webgl") || canvas.getContext("experimental-webgl"));
  } catch {
    return false;
  }
}

class SceneBoundary extends Component<{ fallback: ReactNode; children: ReactNode }, { failed: boolean }> {
  state = { failed: false };
  static getDerivedStateFromError() {
    return { failed: true };
  }
  render() {
    return this.state.failed ? this.props.fallback : this.props.children;
  }
}

/** Crisp inline SVG poster of the Crystalline Memory Ring / Cache Vault for instant LCP, reduced-motion, and no-WebGL fallback. */
export function CacheVaultStaticPoster({ variant }: { variant: "hero" | "backdrop" }) {
  return (
    <svg
      className={"vault3d__poster vault3d__poster--" + variant}
      viewBox="0 0 480 340"
      role="img"
      aria-label="Crystalline memory ring and high-speed cache vault"
      focusable="false"
    >
      <defs>
        <radialGradient id="cmo-vault-glow" cx="50%" cy="50%" r="50%">
          <stop offset="0%" stopColor="#E7B56A" stopOpacity="0.34" />
          <stop offset="55%" stopColor="#9BE7C4" stopOpacity="0.12" />
          <stop offset="100%" stopColor="#101614" stopOpacity="0" />
        </radialGradient>
        <linearGradient id="cmo-vault-facet" x1="0%" y1="0%" x2="100%" y2="100%">
          <stop offset="0%" stopColor="#E7B56A" stopOpacity="0.88" />
          <stop offset="50%" stopColor="#17211D" stopOpacity="0.96" />
          <stop offset="100%" stopColor="#9BE7C4" stopOpacity="0.72" />
        </linearGradient>
      </defs>
      <circle cx="240" cy="170" r="145" fill="url(#cmo-vault-glow)" />
      <g fill="none" strokeLinecap="round">
        <ellipse cx="240" cy="170" rx="164" ry="56" transform="rotate(-18 240 170)" stroke="#F0C48A" strokeOpacity="0.48" strokeWidth="1.4" strokeDasharray="6 6" />
        <ellipse cx="240" cy="170" rx="130" ry="44" transform="rotate(22 240 170)" stroke="#9BE7C4" strokeOpacity="0.68" strokeWidth="1.8" />
        <ellipse cx="240" cy="170" rx="94" ry="32" transform="rotate(-8 240 170)" stroke="#E7B56A" strokeOpacity="0.85" strokeWidth="2.1" />
      </g>
      <g stroke="#E7B56A" strokeWidth="1.4" strokeLinejoin="round">
        <polygon points="240,104 286,170 240,236 194,170" fill="url(#cmo-vault-facet)" />
        <polygon points="240,104 286,170 240,170" fill="#E7B56A" fillOpacity="0.22" />
        <polygon points="240,236 194,170 240,170" fill="#9BE7C4" fillOpacity="0.18" />
        <polygon points="240,144 260,170 240,196 220,170" fill="#9BE7C4" fillOpacity="0.55" stroke="#F6F1E7" strokeOpacity="0.75" />
      </g>
      <g fill="#9BE7C4">
        <circle cx="118" cy="128" r="3.5" />
        <circle cx="362" cy="212" r="3.5" />
        <circle cx="348" cy="124" r="2.8" fill="#E7B56A" />
        <circle cx="132" cy="216" r="2.8" fill="#E7B56A" />
        <circle cx="240" cy="76" r="2.4" fill="#F6F1E7" />
        <circle cx="240" cy="264" r="2.4" fill="#F6F1E7" />
      </g>
    </svg>
  );
}

const STAGE_LABELS: Record<1 | 2 | 3 | 4, string> = {
  1: "Lattice trace",
  2: "Vault solidifying",
  3: "Cache packets live",
  4: "Drag to orbit",
};

export function CacheVaultHero3D({ variant = "hero" }: CacheVaultHero3DProps) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const [shouldLoad, setShouldLoad] = useState(false);
  const [ready, setReady] = useState(false);
  const [stage, setStage] = useState<1 | 2 | 3 | 4>(1);

  useEffect(() => {
    if (prefersReducedMotion() || liteDevice() || !hasWebGL()) return;
    const node = containerRef.current;
    if (!node) return;

    // Desktop only: wait until the browser is idle so the 3D bundle never competes
    // with first paint and hydration.
    let idleId = 0;
    let timer = 0;
    const schedule = () => {
      const w = window as Window & { requestIdleCallback?: (cb: () => void, o?: { timeout: number }) => number };
      if (typeof w.requestIdleCallback === "function") idleId = w.requestIdleCallback(() => setShouldLoad(true), { timeout: 2500 });
      else timer = window.setTimeout(() => setShouldLoad(true), 1200);
    };

    if (typeof IntersectionObserver === "undefined") {
      schedule();
      return () => {
        if (idleId && typeof (window as Window & { cancelIdleCallback?: (id: number) => void }).cancelIdleCallback === "function")
          (window as Window & { cancelIdleCallback?: (id: number) => void }).cancelIdleCallback!(idleId);
        if (timer) window.clearTimeout(timer);
      };
    }

    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) {
          schedule();
          observer.disconnect();
        }
      },
      { rootMargin: "120px" }
    );
    observer.observe(node);
    return () => {
      observer.disconnect();
      if (idleId && typeof (window as Window & { cancelIdleCallback?: (id: number) => void }).cancelIdleCallback === "function")
        (window as Window & { cancelIdleCallback?: (id: number) => void }).cancelIdleCallback!(idleId);
      if (timer) window.clearTimeout(timer);
    };
  }, []);

  const poster = <CacheVaultStaticPoster variant={variant} />;

  return (
    <div
      ref={containerRef}
      className={"vault3d vault3d--" + variant + (ready ? " vault3d--ready" : "")}
      data-vault-3d={variant}
    >
      <div className="vault3d__fallback" aria-hidden={ready ? "true" : undefined}>
        {poster}
      </div>
      {shouldLoad && (
        <SceneBoundary fallback={null}>
          <Suspense fallback={null}>
            <LazyCacheVaultScene variant={variant} onReady={() => setReady(true)} onStageChange={setStage} />
          </Suspense>
        </SceneBoundary>
      )}
      {variant === "hero" && (
        <div className="vault3d__hud" aria-hidden="true">
          <span className="vault3d__badge">
            <span className="vault3d__dot" />
            {ready ? STAGE_LABELS[stage] : "Crystalline cache vault"}
          </span>
        </div>
      )}
    </div>
  );
}
