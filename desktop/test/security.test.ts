import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { CHANNELS, hardenedPrefs, RENDERER_CSP } from "../src/shared/security";

describe("shell hardening", () => {
  it("uses hardened webPreferences", () => {
    const p = hardenedPrefs("/x/preload.js");
    expect(p).toMatchObject({ contextIsolation: true, nodeIntegration: false, sandbox: true, webSecurity: true, webviewTag: false });
    expect("preload" in hardenedPrefs()).toBe(false);
  });
  it("ships the same strict CSP in the page as in the header", () => {
    const html = readFileSync("src/renderer/index.html", "utf8");
    expect(html).toContain('content="' + RENDERER_CSP + '"');
    expect(RENDERER_CSP).not.toMatch(/unsafe-(inline|eval)/);
    expect(RENDERER_CSP).toContain("connect-src 'none'");
  });
  it("preload exposes exactly the allowed channels and no Node APIs", () => {
    const src = readFileSync("src/preload/preload.ts", "utf8");
    const used = [...src.matchAll(/call\("([a-z:A-Z]+)"\)/g)].map((m) => m[1]).sort();
    expect(used).toEqual([...CHANNELS].sort());
    expect(src).not.toMatch(/require\(|\bprocess\.[a-z]|exposeInMainWorld\("(ipcRenderer|electron)"/);
    const main = readFileSync("src/main/main.ts", "utf8");
    expect(main).toContain("untrusted sender");
    expect(main).toContain("enableSandbox");
  });
});
