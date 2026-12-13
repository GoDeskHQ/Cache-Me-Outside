// Confirm-first shredder delete (GoDesk standard): first activation arms with a
// 5 s countdown, the second confirms. The request starts only on confirm, the
// control settles on "Deleted" only after the server says so, and it rolls back
// with a reason on failure. Soft deletes get an Undo toast.
import { useEffect, useRef, useState } from "react";

export type DeleteResult = { ok: true; soft: boolean; undoUntil?: number } | { ok: false; error: string };
export type ShredState = "idle" | "armed" | "shredding" | "deleted" | "error";

export function nextState(s: ShredState, ev: "press" | "cancel" | "ok" | "fail" | "timeout"): ShredState {
  switch (s) {
    case "idle": return ev === "press" ? "armed" : s;
    case "armed": return ev === "press" ? "shredding" : ev === "cancel" || ev === "timeout" ? "idle" : s;
    case "shredding": return ev === "ok" ? "deleted" : ev === "fail" ? "error" : s; // presses ignored in flight
    case "error": return ev === "press" ? "armed" : ev === "cancel" ? "idle" : s;
    default: return s;
  }
}

const ARM_SECONDS = 5;

export function Shredder({ label, itemName, onDelete, onUndo, onSettled }: {
  label?: string;
  itemName: string;
  onDelete: () => Promise<DeleteResult>;
  onUndo?: () => Promise<boolean>;
  onSettled?: () => void;
}) {
  const [state, setState] = useState<ShredState>("idle");
  const [count, setCount] = useState(ARM_SECONDS);
  const [error, setError] = useState("");
  const [undo, setUndo] = useState<{ until: number } | null>(null);
  const [live, setLive] = useState("");
  const ref = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    if (state !== "armed") return;
    setCount(ARM_SECONDS);
    const t = setInterval(() => setCount((c) => {
      if (c <= 1) { setState((s) => nextState(s, "timeout")); setLive("Delete cancelled"); return ARM_SECONDS; }
      return c - 1;
    }), 1000);
    const away = (e: Event) => { if (ref.current && !ref.current.contains(e.target as Node)) { setState("idle"); setLive("Delete cancelled"); } };
    const esc = (e: KeyboardEvent) => { if (e.key === "Escape") { setState("idle"); setLive("Delete cancelled"); } };
    document.addEventListener("pointerdown", away);
    document.addEventListener("keydown", esc);
    return () => { clearInterval(t); document.removeEventListener("pointerdown", away); document.removeEventListener("keydown", esc); };
  }, [state]);

  useEffect(() => {
    if (!undo) return;
    const ms = Math.max(1000, undo.until - Date.now());
    const t = setTimeout(() => { setUndo(null); onSettled?.(); }, ms);
    return () => clearTimeout(t);
  }, [undo]); // eslint-disable-line react-hooks/exhaustive-deps

  async function press() {
    const n = nextState(state, "press");
    if (n === state) return;
    setState(n);
    if (n === "armed") { setLive("Confirm delete " + itemName + "?"); return; }
    if (n !== "shredding") return;
    setLive("Deleting " + itemName);
    const started = Date.now();
    let res: DeleteResult;
    try { res = await onDelete(); } catch (e: any) { res = { ok: false, error: e?.message || "Couldn't delete" }; }
    const wait = Math.max(0, 900 - (Date.now() - started)); // let the paper reach the slit
    setTimeout(() => {
      if (res.ok) {
        setState("deleted");
        setLive(itemName + " deleted");
        if (res.soft && onUndo) setUndo({ until: res.undoUntil ?? Date.now() + 8000 });
        else setTimeout(() => onSettled?.(), 700);
      } else {
        setState("error");
        setError(res.error);
        setLive("Couldn't delete " + itemName + ": " + res.error);
      }
    }, wait);
  }

  async function doUndo() {
    if (!onUndo) return;
    const ok = await onUndo();
    if (ok) { setUndo(null); setState("idle"); setLive(itemName + " restored"); }
    else setLive("Undo failed");
  }

  const text = { idle: label ?? "Delete", armed: "Confirm delete? " + count, shredding: "Deleting…", deleted: "Deleted", error: "Couldn't delete · Retry" }[state];
  return (
    <span className="shred-wrap">
      <button ref={ref} type="button" className={"shred shred--" + state} onClick={press}
        aria-busy={state === "shredding"} aria-label={state === "armed" ? "Confirm delete " + itemName : (label ?? "Delete") + " " + itemName}
        disabled={state === "deleted"}>
        <span className="shred__slit" aria-hidden="true" />
        <span className="shred__paper" aria-hidden="true"><i /><i /><i /><b>{itemName}</b></span>
        <span className="shred__icon" aria-hidden="true">{state === "deleted" ? "✓" : state === "error" ? "!" : <svg viewBox="0 0 24 24" width="18" height="18"><path className="lid" d="M4 7h16M9 7V5h6v2" /><path d="M6 7l1 13h10l1-13M10 11v6M14 11v6" /></svg>}</span>
        <span className="shred__label">{text}</span>
        <span className="shred__comb" aria-hidden="true">{Array.from({ length: 9 }, (_, i) => <i key={i} style={{ animationDelay: i * 20 + "ms" }} />)}</span>
      </button>
      {state === "error" && error && <span className="shred__reason" role="alert">{error}</span>}
      {undo && <span className="toast" role="status">{itemName} deleted. <button type="button" className="link" onClick={doUndo}>Undo</button></span>}
      <span className="sr-only" aria-live={state === "error" ? "assertive" : "polite"}>{live}</span>
    </span>
  );
}
