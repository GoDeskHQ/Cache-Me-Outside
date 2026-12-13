#!/usr/bin/env python3
"""Per-release exposure check and compliance evidence report.

Points at a running cmod (for example the release candidate behind its proxy)
and checks what an outsider can see:

* security headers on the app shell and the API (nosniff, frame denial,
  referrer policy, CSP, HSTS on https)
* /.well-known/security.txt with a Contact and an unexpired Expires
* the public policy pages /privacy, /terms and /security
* nothing that should be private answers: metrics, debug and profiling
  handlers, API docs, dotfiles and source control metadata
* the built shell: index.html loads its hashed JS and CSS with the right types

It writes a JSON evidence report (timestamped, each check mapped to the SOC 2
criteria it supports) and exits 1 when any check fails.

    python3 deploy/ci/exposure-check.py https://cache.example.com --out report.json
"""
import argparse
import datetime
import json
import re
import sys
import urllib.error
import urllib.request

PRIVATE_PATHS = [
    "/api/admin/metrics", "/api/admin/metrics/summary", "/api/admin/audit", "/api/admin/ops",
    "/debug/pprof/", "/debug/vars", "/metrics", "/swagger", "/swagger/index.html", "/openapi.json",
    "/api/docs", "/.env", "/.git/config", "/.git/HEAD", "/server-status",
]
LEAK_MARKERS = ["goroutine", "[core]", "repositoryformatversion", "\"openapi\"", "swagger-ui", "# TYPE ", "memstats", "ref: refs/", "SECRET", "PASSWORD="]
POLICY_PAGES = ["/privacy", "/terms", "/security"]
SOC2 = {
    "headers": ["CC6.1", "CC6.6"], "security_txt": ["CC2.3"], "policy_pages": ["CC2.3", "P1.1"],
    "private_paths": ["CC6.1", "CC6.6", "CC7.1"], "built_shell": ["CC8.1"],
}


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *a, **k):
        return None


def fetch(url, timeout=10):
    req = urllib.request.Request(url, headers={"User-Agent": "cmo-exposure-check"})
    opener = urllib.request.build_opener(NoRedirect)
    try:
        with opener.open(req, timeout=timeout) as r:
            return r.status, {k.lower(): v for k, v in r.headers.items()}, r.read(1 << 20).decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, {k.lower(): v for k, v in (e.headers or {}).items()}, (e.read(1 << 16) or b"").decode("utf-8", "replace")


def is_shell(body):
    return "<div id=\"root\"" in body or "<div id='root'" in body


def check_headers(base, results, get):
    for path in ["/", "/api/health"]:
        status, h, _ = get(base + path)
        missing = []
        if h.get("x-content-type-options", "").lower() != "nosniff":
            missing.append("X-Content-Type-Options: nosniff")
        csp = h.get("content-security-policy", "")
        if h.get("x-frame-options", "").upper() not in ("DENY", "SAMEORIGIN") and "frame-ancestors" not in csp:
            missing.append("frame denial (X-Frame-Options or CSP frame-ancestors)")
        if not h.get("referrer-policy"):
            missing.append("Referrer-Policy")
        if path == "/" and not csp:
            missing.append("Content-Security-Policy")
        if base.startswith("https://") and "max-age" not in h.get("strict-transport-security", ""):
            missing.append("Strict-Transport-Security")
        results.append({"check": "headers", "target": path, "ok": status == 200 and not missing, "detail": "status %d; missing: %s" % (status, ", ".join(missing) or "none")})


def check_security_txt(base, results, get, now):
    status, _, body = get(base + "/.well-known/security.txt")
    contact = re.search(r"(?im)^Contact:\s*\S+", body)
    exp = re.search(r"(?im)^Expires:\s*(\S+)", body)
    ok, detail = status == 200 and bool(contact) and bool(exp), "status %d" % status
    if ok:
        try:
            when = datetime.datetime.fromisoformat(exp.group(1).replace("Z", "+00:00"))
            ok = when > now
            detail = "expires " + exp.group(1)
        except ValueError:
            ok, detail = False, "unparseable Expires"
    elif status == 200:
        detail = "missing Contact or Expires"
    results.append({"check": "security_txt", "target": "/.well-known/security.txt", "ok": ok, "detail": detail})


def check_policies(base, results, get):
    for p in POLICY_PAGES:
        status, h, body = get(base + p)
        ok = status == 200 and "text/html" in h.get("content-type", "")
        results.append({"check": "policy_pages", "target": p, "ok": ok, "detail": "status %d" % status})


def check_private(base, results, get):
    for p in PRIVATE_PATHS:
        status, h, body = get(base + p)
        leaked = False
        if status == 200 and not is_shell(body):
            leaked = True
        if any(m in body for m in LEAK_MARKERS) and not is_shell(body):
            leaked = True
        results.append({"check": "private_paths", "target": p, "ok": not leaked, "detail": "status %d%s" % (status, "; content exposed" if leaked else "")})


def check_shell(base, results, get):
    status, _, body = get(base + "/")
    assets = re.findall(r'(?:src|href)="(/assets/[^"]+\.(js|css))"', body)
    kinds = {k for _, k in assets}
    ok = status == 200 and kinds == {"js", "css"}
    detail = "status %d; assets %s" % (status, ", ".join(a for a, _ in assets) or "none")
    for a, k in assets:
        s, h, b = get(base + a)
        want = "javascript" if k == "js" else "text/css"
        if s != 200 or want not in h.get("content-type", "") or len(b) < 100:
            ok = False
            detail += "; %s bad (%d %s)" % (a, s, h.get("content-type", ""))
    results.append({"check": "built_shell", "target": "/", "ok": ok, "detail": detail})


def run(base, get=fetch, now=None):
    base = base.rstrip("/")
    now = now or datetime.datetime.now(datetime.timezone.utc)
    results = []
    check_headers(base, results, get)
    check_security_txt(base, results, get, now)
    check_policies(base, results, get)
    check_private(base, results, get)
    check_shell(base, results, get)
    for r in results:
        r["soc2"] = SOC2[r["check"]]
    return {"target": base, "generated_at": now.isoformat(), "passed": all(r["ok"] for r in results), "results": results}


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("base_url")
    ap.add_argument("--out", help="write the JSON evidence report here")
    a = ap.parse_args(argv)
    report = run(a.base_url)
    text = json.dumps(report, indent=2)
    if a.out:
        with open(a.out, "w") as f:
            f.write(text + "\n")
    for r in report["results"]:
        print("%-4s %-14s %-30s %s" % ("ok" if r["ok"] else "FAIL", r["check"], r["target"], r["detail"]))
    print("exposure check", "passed" if report["passed"] else "FAILED")
    return 0 if report["passed"] else 1


if __name__ == "__main__":
    sys.exit(main())
