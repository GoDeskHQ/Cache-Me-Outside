import { describe, expect, it } from "vitest";
import { renderToString } from "react-dom/server";
import { App } from "./App";
import { Router, matchRoute } from "./router";
import { SessionProvider } from "./session";
import { nextState } from "./components/Shredder";
import { clickPoint, trackingAllowed } from "./beacon";
import { discounted, money } from "./api";
import { heatAlpha } from "./pages/admin";

const render = (path: string, me: any = null) =>
  renderToString(<Router initial={path}><SessionProvider initial={me}><App /></SessionProvider></Router>);

describe("routing", () => {
  it("matches known routes and falls back to 404", () => {
    expect(matchRoute("/").name).toBe("/");
    expect(matchRoute("/pricing/").name).toBe("/pricing");
    expect(matchRoute("/admin").name).toBe("/admin/ops");
    expect(matchRoute("/app/instances/" + "a".repeat(32))).toEqual({ name: "/app/instance", param: "a".repeat(32) });
    expect(matchRoute("/app/instances/nope").name).toBe("404");
    expect(matchRoute("/wp-admin").name).toBe("404");
  });
  it.each([
    ["/", "The cache that stays"], ["/pricing", "Pay for memory"], ["/contact", "Tell us what you are caching"],
    ["/security", "Reporting a vulnerability"], ["/login", "Sign in"], ["/verify", "Verify your email"], ["/nope", "Cache miss."],
  ])("renders %s", (path, text) => {
    const html = render(path);
    expect(html).toContain(text);
    expect(html).toContain("Cache Me Outside");
  });
  it("register shows the explicit SMS opt-in, unchecked", () => {
    const html = render("/register");
    expect(html).toContain("Reply STOP to opt out");
    expect(html).toMatch(/<input type="checkbox"\/>/);
  });
  it("404 uses the animated brand motif", () => {
    expect(render("/missing")).toContain("/brand/cmo-404-animated-light.svg");
  });
  it("admin area is refused to non-admins (admin@godesk.io included)", () => {
    const me = { user: { id: "1", email: "admin@godesk.io", role: "user", email_verified: true, two_factor_enabled: false, sms_consent: false }, is_admin: false };
    const html = render("/admin/coupons", me);
    expect(html).toContain("Admins only");
    expect(html).not.toContain("Coupon codes");
  });
  it("admins get the admin navigation", () => {
    const me = { user: { id: "1", email: "admin@cachemeoutside.io", role: "admin", email_verified: true, two_factor_enabled: false, sms_consent: false }, is_admin: true };
    const html = render("/admin/ops", me);
    expect(html).toContain("Heatmap");
    expect(html).toContain("Leads");
  });
  it("user console never links to admin ops for regular users", () => {
    const me = { user: { id: "2", email: "u@cache.example", role: "user", email_verified: true, two_factor_enabled: false, sms_consent: false }, is_admin: false };
    const html = render("/app", me);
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
