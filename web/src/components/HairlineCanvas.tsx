import { useEffect, useRef } from "react";

export interface HairlineCanvasProps {
  /** Approved for hero sections and animated 404 pages only. */
  surface: "hero" | "404";
}

function isDarkTheme(): boolean {
  if (typeof document === "undefined") return true;
  const attr = document.documentElement.getAttribute("data-theme");
  if (attr === "dark") return true;
  if (attr === "light") return false;
  return typeof window !== "undefined" && typeof window.matchMedia === "function"
    ? window.matchMedia("(prefers-color-scheme: dark)").matches
    : false;
}

function media(query: string): boolean {
  return typeof window !== "undefined" && typeof window.matchMedia === "function" ? window.matchMedia(query).matches : false;
}

function reducedMotion(): boolean {
  return typeof window === "undefined" || typeof window.matchMedia !== "function"
    ? true
    : window.matchMedia("(prefers-reduced-motion: reduce)").matches;
}

/** Small screens, touch-first devices and low-core CPUs get one static frame instead of a running loop. */
function liteDevice(): boolean {
  if (typeof window === "undefined") return true;
  const narrow = window.innerWidth < 768 || media("(max-width: 767px)");
  const coarse = media("(pointer: coarse)");
  const lowCore = typeof navigator !== "undefined" && (navigator.hardwareConcurrency || 8) <= 4;
  return narrow || coarse || lowCore;
}

/** Clean-room GoDesk pointer-reactive hairline animation for hero and 404 surfaces only.
 *  The animation loop only runs while something is moving: it stops once the lines settle,
 *  while the canvas is offscreen or the tab is hidden, and never starts on lite devices. */
export default function HairlineCanvas({ surface }: HairlineCanvasProps) {
  const canvasRef = useRef<HTMLCanvasElement | null>(null);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas || (typeof navigator !== "undefined" && /jsdom/i.test(navigator.userAgent))) return;
    const ctx = canvas.getContext("2d");
    if (!ctx) return;

    let raf = 0;
    let width = 0;
    let height = 0;
    let dpr = 1;
    let pointerX = -9999;
    let pointerY = -9999;
    let smoothX = -9999;
    let smoothY = -9999;
    let active = false;
    let onscreen = true;
    let disposed = false;
    const staticMode = reducedMotion() || liteDevice();

    // Ambient drift runs for a short, bounded intro and then eases to rest.
    const INTRO_MS = 2400;
    const SETTLE_MS = 900;
    let introStart = 0;
    let amp = 1;
    let lastNow = 0;

    const drawFrame = (time: number) => {
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.clearRect(0, 0, width, height);

      const dark = isDarkTheme();
      const baseStroke = dark ? "rgba(231, 181, 106, 0.13)" : "rgba(23, 33, 29, 0.085)";
      const accentStroke = dark ? "rgba(155, 231, 196, 0.28)" : "rgba(23, 33, 29, 0.19)";

      const rows = surface === "hero" ? 9 : 7;
      const stepY = height / (rows + 1);
      const segments = 28;
      const radius = 190;

      for (let r = 1; r <= rows; r++) {
        const y0 = r * stepY;
        const nearRow = active && Math.abs(smoothY - y0) < radius;
        ctx.beginPath();
        ctx.lineWidth = nearRow ? 1.15 : 0.75;
        ctx.strokeStyle = nearRow ? accentStroke : baseStroke;

        for (let s = 0; s <= segments; s++) {
          const x = (s / segments) * width;
          let dy = staticMode ? 0 : Math.sin(time * 0.0007 + r * 0.9 + s * 0.35) * 3.5 * amp;

          if (active && !staticMode) {
            const dx = x - smoothX;
            const dvy = y0 - smoothY;
            const dist = Math.hypot(dx, dvy);
            if (dist < radius) {
              const force = Math.pow(1 - dist / radius, 2);
              dy += (dvy >= 0 ? 1 : -1) * force * 24;
            }
          }

          if (s === 0) ctx.moveTo(x, y0 + dy);
          else ctx.lineTo(x, y0 + dy);
        }
        ctx.stroke();
      }
    };

    const resize = () => {
      const parent = canvas.parentElement;
      width = Math.max(parent?.clientWidth || window.innerWidth, 300);
      height = Math.max(parent?.clientHeight || 420, 260);
      dpr = Math.min(window.devicePixelRatio || 1, 2);
      canvas.width = Math.floor(width * dpr);
      canvas.height = Math.floor(height * dpr);
      canvas.style.width = width + "px";
      canvas.style.height = height + "px";
      if (staticMode || !raf) drawFrame(staticMode ? 0 : lastNow);
    };

    const canRun = () => !disposed && !staticMode && onscreen && !document.hidden;

    const loop = (now: number) => {
      raf = 0;
      if (!canRun()) return;
      lastNow = now;
      if (!introStart) introStart = now;
      const since = now - introStart;
      amp = since <= INTRO_MS ? 1 : Math.max(0, 1 - (since - INTRO_MS) / SETTLE_MS);

      const prevX = smoothX;
      const prevY = smoothY;
      smoothX += (pointerX - smoothX) * 0.12;
      smoothY += (pointerY - smoothY) * 0.12;
      drawFrame(now);

      const pointerMoving =
        active && (Math.abs(pointerX - smoothX) > 0.3 || Math.abs(pointerY - smoothY) > 0.3 || prevX !== smoothX || prevY !== smoothY);
      if (amp > 0 || pointerMoving) {
        raf = window.requestAnimationFrame(loop);
      } else if (!active) {
        // Fully at rest: draw the straight resting lines once and stop ticking.
        drawFrame(0);
      }
    };

    const wake = () => {
      if (raf || !canRun()) return;
      raf = window.requestAnimationFrame(loop);
    };

    const onMove = (e: PointerEvent) => {
      const rect = canvas.getBoundingClientRect();
      pointerX = e.clientX - rect.left;
      pointerY = e.clientY - rect.top;
      if (!active) {
        smoothX = pointerX;
        smoothY = pointerY;
      }
      active = pointerX >= 0 && pointerX <= rect.width && pointerY >= 0 && pointerY <= rect.height;
      wake();
    };

    const onLeave = () => {
      active = false;
      // Let the lines relax back to their resting shape, then stop.
      introStart = lastNow - INTRO_MS;
      amp = Math.max(amp, 0.0001);
      wake();
    };

    const onVisibility = () => {
      if (document.hidden) {
        if (raf) window.cancelAnimationFrame(raf);
        raf = 0;
      } else {
        wake();
      }
    };

    resize();

    const ro = typeof ResizeObserver !== "undefined" ? new ResizeObserver(resize) : null;
    if (canvas.parentElement) ro?.observe(canvas.parentElement);

    const mo =
      typeof MutationObserver !== "undefined"
        ? new MutationObserver(() => {
            drawFrame(staticMode || !raf ? 0 : lastNow);
          })
        : null;
    mo?.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });

    const io =
      !staticMode && typeof IntersectionObserver !== "undefined"
        ? new IntersectionObserver(
            (entries) => {
              onscreen = entries.some((e) => e.isIntersecting);
              if (!onscreen) {
                if (raf) window.cancelAnimationFrame(raf);
                raf = 0;
              } else {
                wake();
              }
            },
            { threshold: 0 }
          )
        : null;
    io?.observe(canvas);

    if (!staticMode) {
      window.addEventListener("pointermove", onMove, { passive: true });
      window.addEventListener("pointerleave", onLeave, { passive: true });
      document.addEventListener("visibilitychange", onVisibility);
      wake();
    }

    return () => {
      disposed = true;
      if (raf) window.cancelAnimationFrame(raf);
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerleave", onLeave);
      document.removeEventListener("visibilitychange", onVisibility);
      io?.disconnect();
      ro?.disconnect();
      mo?.disconnect();
    };
  }, [surface]);

  return <canvas ref={canvasRef} className={"hairline hairline--" + surface} data-hairline={surface} aria-hidden="true" />;
}
