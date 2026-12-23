import { describe, expect, it } from "vitest";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";
import { Router, matchRoute } from "./router";
import { SessionProvider } from "./session";
import { nextState } from "./components/Shredder";
import { clickPoint, trackingAllowed } from "./beacon";
import { discounted, money } from "./api";
import { KINDS, recallPath } from "./pages/memory";
import { auditQuery, heatAlpha, mergeAudit, uptime } from "./pages/admin";

(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// True while a route-level Suspense boundary (or the session gate) still shows
// its "Loading…" placeholder. Page-internal "Loading…" text uses other markup.
function showsRouteFallback(el: HTMLElement): boolean {
  return Array.from(el.querySelectorAll("div.center-screen.muted")).some((n) => n.textContent === "Loading…");
}

async function render(path: string, me: any = null): Promise<string> {
  const el = document.createElement("div");
  document.body.appendChild(el);
  const root = createRoot(el);
  await act(async () => {
    root.render(<Router initial={path}><SessionProvider initial={me}><App /></SessionProvider></Router>);
    await new Promise((r) => setTimeout(r, 0));
  });
  await act(async () => {
    await new Promise((r) => setTimeout(r, 10));
  });
  // Wave 3 made the public info routes (pricing, about, trust, ...) lazy, so the
  // first render can still show the Suspense "Loading…" fallback when a loaded CI
  // runner resolves the chunk slowly. Wait for the rendered route content instead
  // of a fixed delay; assertions are unchanged.
  const deadline = Date.now() + 5000;
  while (showsRouteFallback(el) && Date.now() < deadline) {
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20));
    });
  }
  const html = el.innerHTML;
  await act(async () => { root.unmount(); });
  el.remove();
  return html;
}

describe("routing", () => {
  it("matches known routes and falls back to 404", () => {
    expect(matchRoute("/").name).toBe("/");
    expect(matchRoute("/pricing/").name).toBe("/pricing");
    expect(matchRoute("/about").name).toBe("/about");
    expect(matchRoute("/trust").name).toBe("/trust");
    expect(matchRoute("/admin").name).toBe("/admin/ops");
    expect(matchRoute("/admin/audit").name).toBe("/admin/audit");
    expect(matchRoute("/app/activity").name).toBe("/app/activity");
    expect(matchRoute("/app/memory").name).toBe("/app/memory");
    expect(matchRoute("/app/instances/" + "a".repeat(32))).toEqual({ name: "/app/instance", param: "a".repeat(32) });
    expect(matchRoute("/app/instances/nope").name).toBe("404");
    expect(matchRoute("/wp-admin").name).toBe("404");
  });
  it.each([
    ["/", "The cache that stays"], ["/pricing", "Pay for memory"], ["/about", "About Cache Me Outside"],
    ["/trust", "Trust &amp; Compliance"], ["/contact", "Tell us what you are caching"],
    ["/security", "Reporting a vulnerability"], ["/login", "Sign in"], ["/verify", "Verify your email"], ["/nope", "Page not found"],
  ])("renders %s", async (path, text) => {
    const html = await render(path);
    expect(html).toContain(text);
    expect(html).toContain("Cache Me Outside");
  });
  it.each([
    ["/security", "2026-12-12"], ["/about", "2026-12-21"], ["/trust", "2026-12-21"],
    ["/privacy", "2026-12-12"], ["/terms", "2026-12-12"],
  ])("%s shows its visible Last updated date", async (path, date) => {
    const html = (await render(path)).replace(/<!-- -->/g, "");
    expect(html).toMatch(new RegExp('<p class="muted">Last updated ' + date + "</p>"));
  });
  it("public pages contain no external cache brand names", async () => {
    for (const p of ["/", "/pricing", "/about", "/trust", "/security", "/contact"]) {
      const html = await render(p);
      expect(html).not.toMatch(/\b(redis|valkey)\b/i);
    }
  });
  it("register shows the explicit SMS opt-in, unchecked", async () => {
    const html = await render("/register");
    expect(html).toContain("Reply STOP to opt out");
    expect(html).toMatch(/<input type="checkbox">/);
  });
  it("404 uses the animated brand motif", async () => {
    expect(await render("/missing")).toContain("/brand/cmo-404-animated-light.svg");
  });
  it("admin area is refused to non-admins (admin@godesk.io included)", async () => {
    const me = { user: { id: "1", email: "admin@godesk.io", role: "user", email_verified: true, two_factor_enabled: false, sms_consent: false }, is_admin: false };
    const html = await render("/admin/coupons", me);
    expect(html).toContain("Admins only");
    expect(html).not.toContain("Coupon codes");
  });
  it("admins get the admin navigation", async () => {
    const me = { user: { id: "1", email: "admin@cachemeoutside.co", role: "admin", email_verified: true, two_factor_enabled: false, sms_consent: false }, is_admin: true };
    const html = await render("/admin/ops", me);
    expect(html).toContain("Heatmap");
    expect(html).toContain("Leads");
  });
  it("user console never links to admin ops for regular users", async () => {
    const me = { user: { id: "2", email: "u@cache.example", role: "user", email_verified: true, two_factor_enabled: false, sms_consent: false }, is_admin: false };
    const html = await render("/app", me);
    expect(html).toContain("Instances");
    expect(html).not.toContain("Admin dashboard");
  });
});

describe("shredder state machine", () => {
  it("never deletes on the first press and ignores presses in flight", () => {
    expect(nextState("idle", "press")).toBe("armed");
    expect(nextState("armed", "timeout")).toBe("idle");
    expect(nextState("armed", "cancel")).toBe("idle");
    expect(nextState("armed", "press")).toBe("shredding");
    expect(nextState("shredding", "press")).toBe("shredding");
    expect(nextState("shredding", "fail")).toBe("error");
    expect(nextState("error", "press")).toBe("armed");
    expect(nextState("shredding", "ok")).toBe("deleted");
    expect(nextState("idle", "ok")).toBe("idle");
  });
});

describe("helpers", () => {
  it("coupon math matches the server", () => {
    expect(discounted(2900, 25)).toBe(2175);
    expect(discounted(999, 100)).toBe(0);
    expect(money(2900)).toBe("$29");
    expect(money(2175)).toBe("$21.75");
  });
  it("beacon honours DNT and GPC and clamps coordinates", () => {
    expect(trackingAllowed({ doNotTrack: "1" })).toBe(false);
    expect(trackingAllowed({ globalPrivacyControl: true })).toBe(false);
    expect(trackingAllowed({})).toBe(true);
    expect(clickPoint(50, 100, 100, 200)).toEqual({ x: 500, y: 500 });
    expect(clickPoint(-5, 9999, 100, 200)).toEqual({ x: 0, y: 1000 });
  });
  it("heat opacity scales to the busiest cell", () => {
    expect(heatAlpha(0, 0)).toBe(0);
    expect(heatAlpha(10, 10)).toBeCloseTo(0.85);
  });
});

describe("audit log and metrics helpers", () => {
  const admin = { user: { id: "1", email: "admin@cachemeoutside.co", role: "admin", email_verified: true, two_factor_enabled: false, sms_consent: false }, is_admin: true };
  it("renders the audit page with filters for admins", async () => {
    const html = await render("/admin/audit", admin);
    expect(html).toContain("Audit log");
    expect(html).toContain("Filter by actor email");
    expect(html).toContain("Secrets are never recorded");
  });
  it("builds paginated, filtered queries", () => {
    expect(auditQuery("", "")).toBe("/api/admin/audit?limit=50");
    expect(auditQuery("auth.", " ops@example.com ", 1700000000)).toBe("/api/admin/audit?limit=50&action=auth.&actor=ops%40example.com&before=1700000000");
  });
  it("merges older pages without duplicates", () => {
    const a = { id: "a", at: 3, action: "auth.login", result: "ok" }, b = { id: "b", at: 2, action: "auth.login", result: "ok" };
    expect(mergeAudit([a, b], [b, { ...a, id: "c", at: 2 }]).map((e) => e.id)).toEqual(["a", "b", "c"]);
  });
  it("formats uptime", () => {
    expect(uptime(59)).toBe("0m");
    expect(uptime(3720)).toBe("1h 2m");
    expect(uptime(90000)).toBe("1d 1h");
  });
});

describe("agent memory", () => {
  const me = { user: { id: "2", email: "dev@example.com", role: "user", email_verified: true, two_factor_enabled: false, sms_consent: false }, is_admin: false };
  it("renders the memory console", async () => {
    const html = await render("/app/memory", me);
    expect(html).toContain("Agent memory");
    expect(html).toContain("Create bank");
  });
  it("builds recall paths", () => {
    expect(recallPath("proj", " postgres ", "decision")).toBe("/api/memory/banks/proj/memories?limit=50&q=postgres&kind=decision");
    expect(recallPath("proj", "", "")).toBe("/api/memory/banks/proj/memories?limit=50");
    expect(KINDS).toContain("status");
  });
});

describe("Chrome v-mode pattern attributes", () => {
  it("every pattern compiles with the v flag", async () => {
    const fs = await import("node:fs");
    const path = await import("node:path");
    const files: string[] = [];
    const walk = (d: string) => { for (const f of fs.readdirSync(d)) { const p = path.join(d, f); if (fs.statSync(p).isDirectory()) walk(p); else if (p.endsWith(".tsx") && !p.includes(".test.")) files.push(p); } };
    walk(path.join(__dirname));
    let n = 0;
    for (const f of files) {
      for (const m of fs.readFileSync(f, "utf8").matchAll(/pattern="([^"]*)"/g)) {
        n++;
        expect(() => new RegExp("^(?:" + m[1] + ")$", "v"), f + ": " + m[1]).not.toThrow();
      }
    }
    expect(n).toBeGreaterThan(5);
  });
  it("404 does not repeat the illustration text", async () => {
    const html = await render("/missing");
    expect(html.match(/Cache miss\./g)).toBeNull();
  });
});

describe("Wave 3: 3D vault, hairline, and login wallpaper", () => {
  it("renders the crystalline cache vault fallback on / and /login", async () => {
    const homeHtml = await render("/");
    expect(homeHtml).toContain('data-vault-3d="hero"');
    expect(homeHtml).toContain("Crystalline memory ring and high-speed cache vault");

    const loginHtml = await render("/login");
    expect(loginHtml).toContain('data-vault-3d="backdrop"');
    expect(loginHtml).toContain("auth__frost");
    expect(loginHtml).toContain("auth__card");
  });

  it("renders Hairline strictly on hero (/) and 404 only", async () => {
    const homeHtml = await render("/");
    const nfHtml = await render("/does-not-exist");
    expect(homeHtml).toContain('data-hairline="hero"');
    expect(nfHtml).toContain('data-hairline="404"');

    for (const p of ["/pricing", "/about", "/trust", "/security", "/contact", "/login"]) {
      const html = await render(p);
      expect(html).not.toContain("data-hairline=");
    }
  });
});
