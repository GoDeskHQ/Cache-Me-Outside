// Prerenders the public info pages with React's server renderer into
// dist/prerender/<route>.html. cmod injects these into #root so the full page
// (header, content, footer) paints before the bundle runs, and the client
// hydrates the same markup instead of repainting it.
import { build } from "vite";
import { mkdirSync, writeFileSync, rmSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const web = join(dirname(fileURLToPath(import.meta.url)), "..");
const tmp = join(web, ".prerender-tmp");
const out = join(web, "dist", "prerender");
const routes = ["pricing", "about", "trust", "security", "privacy", "terms", "cookies", "contact"];

try {
  await build({
    root: web,
    logLevel: "warn",
    build: { ssr: join(web, "src", "entry-server.tsx"), outDir: tmp, emptyOutDir: true, copyPublicDir: false },
  });
  const { render } = await import(pathToFileURL(join(tmp, "entry-server.js")).href);
  rmSync(out, { recursive: true, force: true });
  mkdirSync(out, { recursive: true });
  for (const r of routes) {
    const html = await render("/" + r);
    if (!html.includes("<main id=\"main\">") || html.includes("Switched to client rendering")) {
      throw new Error("prerender of /" + r + " is incomplete");
    }
    writeFileSync(join(out, r + ".html"), html);
  }
  console.log("prerendered " + routes.length + " public pages into dist/prerender");
} finally {
  rmSync(tmp, { recursive: true, force: true });
}
