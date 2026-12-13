// RESP2/RESP3 codec shared by the main process (connections) and tests.

export type RespValue =
  | string
  | number
  | bigint
  | boolean
  | null
  | RespError
  | RespValue[]
  | { map: [RespValue, RespValue][] };

export class RespError {
  constructor(public readonly message: string) {}
}

const enc = new TextEncoder();
const dec = new TextDecoder();

export function encodeCommand(argv: string[]): Uint8Array {
  const parts: Uint8Array[] = [enc.encode("*" + argv.length + "\r\n")];
  for (const a of argv) {
    const b = enc.encode(a);
    parts.push(enc.encode("$" + b.length + "\r\n"), b, enc.encode("\r\n"));
  }
  let n = 0;
  for (const p of parts) n += p.length;
  const out = new Uint8Array(n);
  let o = 0;
  for (const p of parts) {
    out.set(p, o);
    o += p.length;
  }
  return out;
}

export const MAX_BULK = 64 * 1024 * 1024;
export const MAX_ITEMS = 1_000_000;

class Incomplete extends Error {}

/** Streaming parser: push bytes, get back every complete reply. */
export class RespParser {
  private buf = new Uint8Array(0);

  push(chunk: Uint8Array): RespValue[] {
    const merged = new Uint8Array(this.buf.length + chunk.length);
    merged.set(this.buf);
    merged.set(chunk, this.buf.length);
    this.buf = merged;
    const out: RespValue[] = [];
    let pos = 0;
    for (;;) {
      try {
        const [v, next] = this.parse(pos);
        out.push(v);
        pos = next;
      } catch (e) {
        if (e instanceof Incomplete) break;
        throw e;
      }
    }
    this.buf = this.buf.slice(pos);
    return out;
  }

  private line(pos: number): [string, number] {
    for (let i = pos; i + 1 < this.buf.length; i++) {
      if (this.buf[i] === 13 && this.buf[i + 1] === 10) {
        if (i - pos > 64 * 1024) throw new Error("RESP line too long");
        return [dec.decode(this.buf.subarray(pos, i)), i + 2];
      }
    }
    if (this.buf.length - pos > 64 * 1024) throw new Error("RESP line too long");
    throw new Incomplete();
  }

  private count(s: string, max: number): number {
    if (!/^-?\d+$/.test(s)) throw new Error("bad RESP length " + s);
    const n = Number(s);
    if (n > max) throw new Error("RESP reply too large");
    return n;
  }

  private parse(pos: number): [RespValue, number] {
    if (pos >= this.buf.length) throw new Incomplete();
    const t = String.fromCharCode(this.buf[pos]);
    const [s, next] = this.line(pos + 1);
    switch (t) {
      case "+":
        return [s, next];
      case "-":
        return [new RespError(s), next];
      case ":":
        return [Number.isSafeInteger(Number(s)) ? Number(s) : BigInt(s), next];
      case "(":
        return [BigInt(s), next];
      case ",":
        return [s === "inf" ? Infinity : s === "-inf" ? -Infinity : Number(s), next];
      case "#":
        return [s === "t", next];
      case "_":
        return [null, next];
      case "$":
      case "=":
      case "!": {
        const n = this.count(s, MAX_BULK);
        if (n < 0) return [null, next];
        if (next + n + 2 > this.buf.length) throw new Incomplete();
        let body = dec.decode(this.buf.subarray(next, next + n));
        if (t === "=") body = body.slice(4); // verbatim "txt:" prefix
        return [t === "!" ? new RespError(body) : body, next + n + 2];
      }
      case "*":
      case "~":
      case ">": {
        const n = this.count(s, MAX_ITEMS);
        if (n < 0) return [null, next];
        const items: RespValue[] = [];
        let p = next;
        for (let i = 0; i < n; i++) {
          const [v, q] = this.parse(p);
          items.push(v);
          p = q;
        }
        return [items, p];
      }
      case "%":
      case "|": {
        const n = this.count(s, MAX_ITEMS);
        const map: [RespValue, RespValue][] = [];
        let p = next;
        for (let i = 0; i < n; i++) {
          const [k, q] = this.parse(p);
          const [v, r] = this.parse(q);
          map.push([k, v]);
          p = r;
        }
        if (t === "|") return this.parse(p); // attributes precede the real reply
        return [{ map }, p];
      }
      default:
        throw new Error("unknown RESP type " + JSON.stringify(t));
    }
  }
}

/** JSON-safe form for IPC and display. */
export type Plain = string | number | boolean | null | { error: string } | Plain[] | { [k: string]: Plain };

export function toPlain(v: RespValue): Plain {
  if (v instanceof RespError) return { error: v.message };
  if (typeof v === "bigint") return v.toString();
  if (typeof v === "number" && !Number.isFinite(v)) return String(v);
  if (Array.isArray(v)) return v.map(toPlain);
  if (v !== null && typeof v === "object") {
    const o: { [k: string]: Plain } = {};
    for (const [k, val] of v.map) o[String(toPlain(k))] = toPlain(val);
    return o;
  }
  return v;
}

/** Parses INFO output into section -> key -> value. */
export function parseInfo(text: string): Record<string, Record<string, string>> {
  const out: Record<string, Record<string, string>> = {};
  let section = "default";
  for (const raw of text.split(/\r?\n/)) {
    const line = raw.trim();
    if (!line) continue;
    if (line.startsWith("#")) {
      section = line.slice(1).trim().toLowerCase();
      continue;
    }
    const i = line.indexOf(":");
    if (i > 0) (out[section] ??= {})[line.slice(0, i)] = line.slice(i + 1);
  }
  return out;
}
