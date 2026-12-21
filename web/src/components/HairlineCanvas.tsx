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

function reducedMotion(): boolean {
  return typeof window !== "undefined" && typeof window.matchMedia === "function"
    ? window.matchMedia("(prefers-reduced-motion: reduce)").matches
    : true;
}

/** Clean-room GoDesk pointer-reactive hairline animation for hero and 404 surfaces only. */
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
    const staticMode = reducedMotion();

    const resize = () => {
      const parent = canvas.parentElement;
      width = Math.max(parent?.clientWidth || window.innerWidth, 300);
      height = Math.max(parent?.clientHeight || 420, 260);
      dpr = Math.min(window.devicePixelRatio || 1, 2);
      canvas.width = Math.floor(width * dpr);
      canvas.height = Math.floor(height * dpr);
      canvas.style.width = width + "px";
      canvas.style.height = height + "px";
      drawFrame(0);
    };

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
          let dy = staticMode ? 0 : Math.sin(time * 0.0007 + r * 0.9 + s * 0.35) * 3.5;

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

    const onMove = (e: PointerEvent) => {
      const rect = canvas.getBoundingClientRect();
      pointerX = e.clientX - rect.left;
      pointerY = e.clientY - rect.top;
      if (!active) {
        smoothX = pointerX;
        smoothY = pointerY;
      }
      active = pointerX >= 0 && pointerX <= rect.width && pointerY >= 0 && pointerY <= rect.height;
    };

    const onLeave = () => {
      active = false;
    };

    resize();

    const ro = typeof ResizeObserver !== "undefined" ? new ResizeObserver(resize) : null;
    if (canvas.parentElement) ro?.observe(canvas.parentElement);

    const mo =
      typeof MutationObserver !== "undefined"
        ? new MutationObserver(() => {
            if (staticMode) drawFrame(0);
          })
        : null;
    mo?.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });

    if (!staticMode) {
      window.addEventListener("pointermove", onMove, { passive: true });
      window.addEventListener("pointerleave", onLeave, { passive: true });

      const loop = (now: number) => {
        raf = window.requestAnimationFrame(loop);
        if (document.hidden) return;
        smoothX += (pointerX - smoothX) * 0.12;
        smoothY += (pointerY - smoothY) * 0.12;
        drawFrame(now);
      };
      raf = window.requestAnimationFrame(loop);
    }

    return () => {
      window.cancelAnimationFrame(raf);
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerleave", onLeave);
      ro?.disconnect();
      mo?.disconnect();
    };
  }, [surface]);

  return <canvas ref={canvasRef} className={"hairline hairline--" + surface} data-hairline={surface} aria-hidden="true" />;
}
