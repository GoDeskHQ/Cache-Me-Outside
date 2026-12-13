import { useEffect, useState, type ReactNode } from "react";
import { api, ApiError } from "../api";

export function Mark({ size = 34 }: { size?: number }) {
  return (
    <picture>
      <source srcSet="/brand/cmo-mark-dark-mode.svg" media="(prefers-color-scheme: dark)" />
      <img src="/brand/cmo-mark-light-mode.svg" width={Math.round(size * 1.49)} height={size} alt="" className="mark" />
    </picture>
  );
}

export function Field({ label, hint, children }: { label: string; hint?: ReactNode; children: ReactNode }) {
  return <label className="field"><span className="field__label">{label}</span>{children}{hint && <span className="field__hint">{hint}</span>}</label>;
}

export function Notice({ kind = "info", children }: { kind?: "info" | "error" | "ok"; children: ReactNode }) {
  return <div className={"notice notice--" + kind} role={kind === "error" ? "alert" : "status"}>{children}</div>;
}

export const errText = (e: unknown) => (e instanceof ApiError ? e.message : "Something went wrong. Try again.");

/** Loads JSON from the API; reload() refetches. */
export function useApi<T>(path: string | null) {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState("");
  const [n, setN] = useState(0);
  useEffect(() => {
    if (!path) return;
    let live = true;
    api<T>("GET", path).then((d) => live && (setData(d), setError(""))).catch((e) => live && setError(errText(e)));
    return () => { live = false; };
  }, [path, n]);
  return { data, error, reload: () => setN((x) => x + 1), setData };
}

export function Stat({ label, value, tone }: { label: string; value: ReactNode; tone?: "ok" | "warn" }) {
  return <div className={"stat" + (tone ? " stat--" + tone : "")}><span>{label}</span><strong>{value}</strong></div>;
}
