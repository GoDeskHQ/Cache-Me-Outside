// Server profiles: a control plane URL or a direct Redis-compatible endpoint.
// Secrets are never part of a profile; they live in OS-encrypted storage.

export type ControlProfile = { id: string; kind: "control"; name: string; url: string };
export type DirectProfile = {
  id: string;
  kind: "direct";
  name: string;
  host: string;
  port: number;
  tls: boolean;
  username: string;
  servername?: string;
  insecureSkipVerify?: false;
};
export type Profile = ControlProfile | DirectProfile;

const NAME = /^[\p{L}\p{N} ._-]{1,64}$/u;
const HOST = /^(?=.{1,253}$)[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$|^\[?[0-9a-fA-F:.]+\]?$/;
const ID = /^[a-z0-9-]{8,64}$/;

export function isLoopback(host: string): boolean {
  const h = host.replace(/^\[|\]$/g, "").toLowerCase();
  return h === "localhost" || h === "::1" || /^127\.\d+\.\d+\.\d+$/.test(h);
}

/** Control plane URLs must be https (http only for loopback). */
export function checkControlURL(raw: string): string {
  let u: URL;
  try {
    u = new URL(raw);
  } catch {
    throw new Error("enter a full URL, e.g. https://cmo.example.com");
  }
  if (u.username || u.password) throw new Error("the URL must not contain credentials");
  if (u.protocol !== "https:" && !(u.protocol === "http:" && isLoopback(u.hostname))) {
    throw new Error("the control plane URL must use https");
  }
  return u.origin;
}

export function validateProfile(input: unknown): Profile {
  if (!input || typeof input !== "object") throw new Error("profile must be an object");
  const p = input as Record<string, unknown>;
  const id = String(p.id ?? "");
  const name = String(p.name ?? "").trim();
  if (!ID.test(id)) throw new Error("invalid profile id");
  if (!NAME.test(name)) throw new Error("name: 1-64 letters, digits, spaces, . _ -");
  if (p.kind === "control") return { id, kind: "control", name, url: checkControlURL(String(p.url ?? "")) };
  if (p.kind !== "direct") throw new Error("kind must be control or direct");
  const host = String(p.host ?? "").trim();
  const port = Number(p.port);
  if (!HOST.test(host)) throw new Error("invalid host");
  if (!Number.isInteger(port) || port < 1 || port > 65535) throw new Error("port must be 1-65535");
  const username = String(p.username ?? "").trim();
  if (username.length > 128 || /\s/.test(username)) throw new Error("invalid username");
  const tls = p.tls === true;
  if (!tls && !isLoopback(host) && p.allowPlaintext !== true) {
    throw new Error("TLS is required for non-local servers (tick 'allow plaintext' to override)");
  }
  const out: DirectProfile = { id, kind: "direct", name, host, port, tls, username };
  if (typeof p.servername === "string" && p.servername.trim()) {
    if (!HOST.test(p.servername.trim())) throw new Error("invalid TLS server name");
    out.servername = p.servername.trim();
  }
  return out;
}
