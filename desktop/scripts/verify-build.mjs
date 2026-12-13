// Fails the build when the packaged renderer or main process is incomplete or
// when the shell loses its hardening.
import { existsSync, readFileSync } from "node:fs";

const fail = (m) => {
  console.error("verify-build: " + m);
  process.exit(1);
};
const need = ["dist/renderer/index.html", "dist/renderer/logo.png", "dist/app/main/main.js", "dist/app/preload/preload.js", "dist/app/shared/security.js"];
for (const f of need) if (!existsSync(f)) fail("missing " + f);
const html = readFileSync("dist/renderer/index.html", "utf8");
if (!/<script type="module"[^>]*src="\.\/assets\/[^"]+\.js"/.test(html)) fail("index.html does not load the built bundle");
if (!/<link rel="stylesheet"[^>]*href="\.\/assets\/[^"]+\.css"/.test(html)) fail("index.html does not load the built CSS");
if (html.includes("/src/") || html.includes("main.ts")) fail("index.html still points at sources");
if (!html.includes("script-src 'self'") || html.includes("unsafe-inline") || html.includes("unsafe-eval")) fail("CSP missing or weakened");
const main = readFileSync("dist/app/main/main.js", "utf8");
const sec = readFileSync("dist/app/shared/security.js", "utf8");
for (const s of ["contextIsolation: true", "nodeIntegration: false", "sandbox: true"]) if (!sec.includes(s)) fail("webPreferences lost " + s);
if (!main.includes("enableSandbox")) fail("app sandbox not enabled");
const preload = readFileSync("dist/app/preload/preload.js", "utf8");
if (/require\((?!"electron")/.test(preload)) fail("preload requires something other than electron");
console.log("verify-build: ok");
