// Studio operations behind IPC. Every input from the renderer is validated.
import { randomUUID } from "node:crypto";
import { needsConfirm } from "../shared/tokenize.js";
import { parseInfo, RespError, toPlain, type Plain, type RespValue } from "../shared/resp.js";
import { Conn } from "./conn.js";
import { getProfile, getSecret } from "./store.js";

const conns = new Map<string, Conn>();

function str(v: unknown, what: string, max = 1024 * 1024): string {
  if (typeof v !== "string" || v.length > max) throw new Error("invalid " + what);
  return v;
}

function conn(id: unknown): Conn {
  const c = conns.get(str(id, "connection", 64));
  if (!c) throw new Error("not connected");
  return c;
}

async function ok(c: Conn, argv: string[]): Promise<RespValue> {
  const r = await c.call(argv);
  if (r instanceof RespError) throw new Error(r.message);
  return r;
}

export async function connect(profileId: unknown): Promise<{ id: string }> {
  const p = getProfile(str(profileId, "profile", 64));
  if (p.kind !== "direct") throw new Error("not a direct instance profile");
  const c = await Conn.open({ host: p.host, port: p.port, tls: p.tls, servername: p.servername, username: p.username, password: getSecret(p.id) });
  const id = randomUUID();
  conns.set(id, c);
  return { id };
}

export function disconnect(id: unknown) {
  const k = str(id, "connection", 64);
  conns.get(k)?.close();
  conns.delete(k);
}

export function disconnectAll() {
  for (const c of conns.values()) c.close();
  conns.clear();
}

export async function command(id: unknown, argv: unknown, confirmed: unknown): Promise<Plain> {
  if (!Array.isArray(argv) || argv.length === 0 || argv.length > 10_000) throw new Error("invalid command");
  const args = argv.map((a) => str(a, "argument"));
  const cmd = args[0].toUpperCase();
  if (["SUBSCRIBE", "PSUBSCRIBE", "SSUBSCRIBE", "MONITOR", "SYNC", "PSYNC", "QUIT", "RESET", "HELLO"].includes(cmd)) {
    throw new Error(cmd + " is not supported in the console");
  }
  if (needsConfirm(args) && confirmed !== true) throw new Error("CONFIRM_REQUIRED");
  return toPlain(await conn(id).call(args));
}

export async function scan(id: unknown, cursor: unknown, pattern: unknown, count: unknown) {
  const c = conn(id);
  const n = Math.min(Math.max(Number(count) || 200, 10), 5000);
  const r = (await ok(c, ["SCAN", str(cursor, "cursor", 32), "MATCH", str(pattern, "pattern", 1024) || "*", "COUNT", String(n)])) as RespValue[];
  const keys = (r[1] as string[]) ?? [];
  const types = await Promise.all(keys.map((k) => ok(c, ["TYPE", k]).catch(() => "unknown")));
  return { cursor: String(r[0]), keys: keys.map((k, i) => ({ key: k, type: String(types[i]) })) };
}

const PREVIEW = 200;

export async function inspect(id: unknown, keyIn: unknown) {
  const c = conn(id);
  const key = str(keyIn, "key");
  const type = String(await ok(c, ["TYPE", key]));
  const ttl = Number(await ok(c, ["PTTL", key]));
  let value: Plain = null;
  let length: number | null = null;
  switch (type) {
    case "string":
      value = toPlain(await ok(c, ["GETRANGE", key, "0", String(512 * 1024 - 1)]));
      length = Number(await ok(c, ["STRLEN", key]));
      break;
    case "hash": {
      length = Number(await ok(c, ["HLEN", key]));
      const r = (await ok(c, ["HSCAN", key, "0", "COUNT", String(PREVIEW)])) as RespValue[];
      const flat = r[1] as string[];
      const o: Record<string, string> = {};
      for (let i = 0; i + 1 < flat.length; i += 2) o[flat[i]] = flat[i + 1];
      value = o;
      break;
    }
    case "list":
      length = Number(await ok(c, ["LLEN", key]));
      value = toPlain(await ok(c, ["LRANGE", key, "0", String(PREVIEW - 1)]));
      break;
    case "set":
      length = Number(await ok(c, ["SCARD", key]));
      value = toPlain(((await ok(c, ["SSCAN", key, "0", "COUNT", String(PREVIEW)])) as RespValue[])[1]);
      break;
    case "zset":
      length = Number(await ok(c, ["ZCARD", key]));
      value = toPlain(await ok(c, ["ZRANGE", key, "0", String(PREVIEW - 1), "WITHSCORES"]));
      break;
    case "stream":
      length = Number(await ok(c, ["XLEN", key]));
      value = toPlain(await ok(c, ["XRANGE", key, "-", "+", "COUNT", "50"]));
      break;
    case "none":
      throw new Error("key no longer exists");
  }
  return { key, type, ttlMs: ttl, length, value };
}

export async function setString(id: unknown, key: unknown, value: unknown) {
  await ok(conn(id), ["SET", str(key, "key"), str(value, "value", 512 * 1024 * 1024), "KEEPTTL"]);
}

export async function setHashField(id: unknown, key: unknown, field: unknown, value: unknown) {
  await ok(conn(id), ["HSET", str(key, "key"), str(field, "field"), str(value, "value")]);
}

export async function setTTL(id: unknown, key: unknown, seconds: unknown) {
  const k = str(key, "key");
  const s = Number(seconds);
  if (s === -1) await ok(conn(id), ["PERSIST", k]);
  else if (Number.isInteger(s) && s > 0) await ok(conn(id), ["EXPIRE", k, String(s)]);
  else throw new Error("TTL must be a positive number of seconds, or -1 to persist");
}

/** Confirm-first delete: the renderer must echo the exact key name. */
export async function del(id: unknown, key: unknown, confirm: unknown) {
  const k = str(key, "key");
  if (confirm !== k) throw new Error("confirmation does not match the key");
  const n = Number(await ok(conn(id), ["UNLINK", k]));
  if (n !== 1) throw new Error("key was not deleted (it may already be gone)");
  return { deleted: n };
}

export async function info(id: unknown) {
  const c = conn(id);
  const text = String(await ok(c, ["INFO"]));
  return parseInfo(text);
}

export async function slowlog(id: unknown, count: unknown) {
  const n = Math.min(Math.max(Number(count) || 50, 1), 500);
  const r = (await ok(conn(id), ["SLOWLOG", "GET", String(n)])) as RespValue[];
  return r.map((e) => {
    const x = e as RespValue[];
    return { id: Number(x[0]), at: Number(x[1]), micros: Number(x[2]), args: toPlain(x[3]) as string[], client: String(x[4] ?? ""), name: String(x[5] ?? "") };
  });
}
