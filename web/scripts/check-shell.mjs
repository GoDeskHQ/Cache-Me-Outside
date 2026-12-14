#!/usr/bin/env node
// Built-shell check: proves dist/ is a real build, not an empty shell.
// 1. index.html references hashed JS and CSS that exist and are non-trivial.
// 2. No inline scripts (cmod's CSP forbids them).
// 3. The bundle actually runs in a DOM and renders the app into #root
//    (landing page, 404 page) with the stylesheet's brand tokens present.
// 4. Brand assets referenced by the shell exist.
import { readFileSync, existsSync, statSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { JSDOM, VirtualConsole } from "jsdom";

const dist = process.argv[2] || join(dirname(fileURLToPath(import.meta.url)), "..", "dist");
const fail = (m) => { console.error("built-shell check FAILED: " + m); process.exit(1); };
const indexPath = join(dist, "index.html");
if (!existsSync(indexPath)) fail("dist/index.html is missing (run npm run build)");
const html = readFileSync(indexPath, "utf8");

const scripts = [...html.matchAll(/<script\b([^>]*)>([\s\S]*?)<\/script>/g)];
const srcs = scripts.map((m) => (m[1].match(/src="([^"]+)"/) || [])[1]).filter(Boolean);
if (scripts.some((m) => m[2].trim() !== "")) fail("inline <script> found");
// The only extra script allowed is the traffic beacon (/traffic.js).
const bundles = srcs.filter((s) => s !== "/traffic.js");
if (!srcs.includes("/traffic.js")) fail("index.html does not load /traffic.js");
if (bundles.length !== 1 || !/^\/assets\/index-[\w-]+\.js$/.test(bundles[0])) fail("expected one hashed /assets/index-*.js, got " + JSON.stringify(srcs));
const bundleSrc = bundles[0];
if (html.includes("/src/") || srcs.some((s) => s.includes("/src/"))) fail("index.html still points at source files (unbuilt shell)");
const css = [...html.matchAll(/<link rel="stylesheet"[^>]*href="([^"]+)"/g)].map((m) => m[1]);
if (css.length < 1 || !/^\/assets\/index-[\w-]+\.css$/.test(css[0])) fail("expected a hashed stylesheet, got " + JSON.stringify(css));
for (const [p, min] of [[bundleSrc, 20000], [css[0], 4000], ["/traffic.js", 500]]) {
  const f = join(dist, p);
  if (!existsSync(f) || statSync(f).size < min) fail(p + " missing or too small");
}
const cssText = readFileSync(join(dist, css[0]), "utf8");
for (const tok of ["--cmo-forest", "--cmo-gold", ".shred", "prefers-reduced-motion"]) if (!cssText.includes(tok)) fail("stylesheet lacks " + tok);
for (const a of ["favicon.ico", "favicon.svg", "site.webmanifest", "apple-touch-icon.png", "brand/cmo-404-animated-light.svg", "brand/cmo-404-animated-dark.svg", "brand/cmo-mark-light-mode.svg", "brand/cmo-mark-dark-mode.svg"]) {
  if (!existsSync(join(dist, a))) fail("brand asset missing from dist: " + a);
}

const js = readFileSync(join(dist, bundleSrc), "utf8");
if (/^\s*(import|export)\s/m.test(js)) fail("bundle has module import/export statements (expected one self-contained chunk)");

async function renderAt(path) {
  const errors = [];
  const vc = new VirtualConsole();
  vc.on("jsdomError", (e) => errors.push(String(e && e.message || e)));
  vc.on("error", (e) => errors.push(String(e)));
  const dom = new JSDOM(html, { url: "http://localhost" + path, runScripts: "outside-only", pretendToBeVisual: true, virtualConsole: vc });
  const w = dom.window;
  // The app fetches the session and page data; answer like a signed-out server.
  w.fetch = async (url) => {
    const u = String(url);
    const body = u.includes("/api/billing/config") ? { plans: [{ plan: "starter", price_cents: 900, currency: "usd" }], stripe_enabled: false, backup_gateway: "" }
      : u.includes("/api/legal/") ? { title: "Doc", updated: "2026-12-12", sections: [] } : { error: "authentication required" };
    const status = u.includes("/api/account") ? 401 : 200;
    return { ok: status < 400, status, json: async () => body };
  };
  w.matchMedia = w.matchMedia || (() => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
  w.scrollTo = () => {};
  try { w.eval(js); } catch (e) { fail("bundle threw at " + path + ": " + e.message); }
  for (let i = 0; i < 40 && !w.document.querySelector("#root main"); i++) await new Promise((r) => setTimeout(r, 25));
  await new Promise((r) => setTimeout(r, 50));
  const root = w.document.getElementById("root");
  if (errors.length) fail("runtime errors at " + path + ": " + errors.join("; "));
  return root ? root.textContent || "" : "";
}

const home = await renderAt("/");
if (!home.includes("The cache that stays") || !home.includes("Cache Me Outside")) fail("landing page did not render (blank shell?)");
const nf = await renderAt("/definitely-missing");
if (!nf.includes("Page not found")) fail("404 page did not render");
const login = await renderAt("/login");
if (!login.includes("Sign in")) fail("login page did not render");
console.log("built-shell ok: " + bundleSrc + " (" + statSync(join(dist, bundleSrc)).size + " B), " + css[0] + " (" + statSync(join(dist, css[0])).size + " B); rendered /, /login and 404");
process.exit(0);
