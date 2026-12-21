// Site traffic beacon for the visitor heat map: page views and click
// positions on public pages only. No cookies, no identifiers; Do Not Track
// and Global Privacy Control switch it off. Loaded by index.html.
(function () {
  "use strict";
  var PUBLIC = ["/", "/pricing", "/about", "/trust", "/contact", "/privacy", "/terms", "/security"];
  function allowed() {
    return !(navigator.doNotTrack === "1" || navigator.globalPrivacyControl === true);
  }
  function isPublic(p) {
    if (p.length > 1) p = p.replace(/\/+$/, "");
    return PUBLIC.indexOf(p) !== -1;
  }
  function send(body) {
    try {
      fetch("/api/analytics/event", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body), keepalive: true, credentials: "omit" }).catch(function () {});
    } catch (e) { /* never break the page */ }
  }
  function clamp(n) { return Math.max(0, Math.min(1000, Math.round(n))); }
  var last = null;
  function view() {
    var p = location.pathname;
    if (p === last) return;
    last = p;
    if (!allowed() || !isPublic(p)) return;
    send({ kind: "pageview", path: p, vw: innerWidth, vh: innerHeight });
  }
  document.addEventListener("click", function (e) {
    var p = location.pathname;
    if (!allowed() || !isPublic(p)) return;
    var d = document.documentElement;
    send({ kind: "click", path: p, vw: innerWidth, vh: innerHeight,
      x: clamp(e.pageX / Math.max(d.scrollWidth, 1) * 1000), y: clamp(e.pageY / Math.max(d.scrollHeight, 1) * 1000) });
  }, { passive: true });
  ["pushState", "replaceState"].forEach(function (k) {
    var orig = history[k];
    history[k] = function () { var r = orig.apply(this, arguments); setTimeout(view, 0); return r; };
  });
  window.addEventListener("popstate", function () { setTimeout(view, 0); });
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", view); else view();
})();
