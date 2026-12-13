// Profiles live in userData/profiles.json; secrets (control plane tokens,
// Redis passwords) are encrypted with Electron safeStorage (Keychain, DPAPI,
// libsecret/kwallet) into userData/secrets.json and never leave the main
// process. Without OS encryption, secrets are kept in memory for the session.
import { app, safeStorage } from "electron";
import * as fs from "node:fs";
import * as path from "node:path";
import { validateProfile, type Profile } from "../shared/profile.js";

const file = (n: string) => path.join(app.getPath("userData"), n);

function readJSON<T>(name: string, fallback: T): T {
  try {
    return JSON.parse(fs.readFileSync(file(name), "utf8")) as T;
  } catch {
    return fallback;
  }
}

function writeJSON(name: string, v: unknown) {
  const p = file(name);
  fs.mkdirSync(path.dirname(p), { recursive: true, mode: 0o700 });
  const tmp = p + ".tmp";
  fs.writeFileSync(tmp, JSON.stringify(v, null, 2), { mode: 0o600 });
  fs.renameSync(tmp, p);
}

export function listProfiles(): Profile[] {
  const raw = readJSON<unknown[]>("profiles.json", []);
  const out: Profile[] = [];
  for (const p of Array.isArray(raw) ? raw : []) {
    try {
      out.push(validateProfile({ ...(p as object), allowPlaintext: true }));
    } catch {
      /* skip damaged entries */
    }
  }
  return out;
}

export function getProfile(id: string): Profile {
  const p = listProfiles().find((x) => x.id === id);
  if (!p) throw new Error("unknown profile");
  return p;
}

export function saveProfile(input: unknown): Profile {
  const p = validateProfile(input);
  const all = listProfiles().filter((x) => x.id !== p.id);
  all.push(p);
  writeJSON("profiles.json", all);
  return p;
}

export function deleteProfile(id: string) {
  writeJSON("profiles.json", listProfiles().filter((x) => x.id !== id));
  setSecret(id, "");
}

const memory = new Map<string, string>();

export function secureAvailable(): boolean {
  return safeStorage.isEncryptionAvailable();
}

export function setSecret(id: string, secret: string) {
  const all = readJSON<Record<string, string>>("secrets.json", {});
  memory.delete(id);
  delete all[id];
  if (secret) {
    if (secureAvailable()) all[id] = safeStorage.encryptString(secret).toString("base64");
    else memory.set(id, secret);
  }
  writeJSON("secrets.json", all);
}

export function getSecret(id: string): string {
  if (memory.has(id)) return memory.get(id) as string;
  const enc = readJSON<Record<string, string>>("secrets.json", {})[id];
  if (!enc || !secureAvailable()) return "";
  try {
    return safeStorage.decryptString(Buffer.from(enc, "base64"));
  } catch {
    return "";
  }
}

export function hasSecret(id: string): boolean {
  return getSecret(id) !== "";
}
