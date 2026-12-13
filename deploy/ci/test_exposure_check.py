import datetime
import importlib.util
import os
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location("exposure", os.path.join(HERE, "exposure-check.py"))
ex = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ex)

SHELL = '<!doctype html><html><head><link rel="stylesheet" href="/assets/app.css"></head><body><div id="root"></div><script type="module" src="/assets/app.js"><\/script></body></html>'
HDRS = {"x-content-type-options": "nosniff", "x-frame-options": "DENY", "referrer-policy": "no-referrer", "content-security-policy": "default-src 'self'; frame-ancestors 'none'", "strict-transport-security": "max-age=63072000", "content-type": "text/html"}
NOW = datetime.datetime(2026, 12, 1, tzinfo=datetime.timezone.utc)


def site(overrides=None):
    pages = {
        "/api/health": (200, dict(HDRS, **{"content-type": "application/json"}), '{"ok":true}'),
        "/.well-known/security.txt": (200, {"content-type": "text/plain"}, "Contact: mailto:security@example.com\nExpires: 2027-06-01T00:00:00Z\n"),
        "/assets/app.js": (200, {"content-type": "text/javascript"}, "x" * 500),
        "/assets/app.css": (200, {"content-type": "text/css"}, "y" * 500),
        "/api/admin/metrics": (401, {}, '{"error":"auth required"}'),
    }
    pages.update(overrides or {})

    def get(url):
        path = url.split("example.com", 1)[1] or "/"
        if path in pages:
            return pages[path]
        if path.startswith("/api/"):
            return (404, {}, '{"error":"not found"}')
        return (200, HDRS, SHELL)  # SPA fallback
    return get


class ExposureTest(unittest.TestCase):
    def test_clean_site_passes(self):
        r = ex.run("https://cache.example.com", site(), NOW)
        self.assertTrue(r["passed"], [x for x in r["results"] if not x["ok"]])
        self.assertTrue(all(x["soc2"] for x in r["results"]))

    def test_leaks_and_missing_headers_fail(self):
        bad = site({
            "/debug/pprof/": (200, {"content-type": "text/plain"}, "goroutine profile: total 4"),
            "/.git/config": (200, {"content-type": "text/plain"}, "[core]\n\trepositoryformatversion = 0"),
            "/api/health": (200, {"content-type": "application/json"}, "{}"),
        })
        r = ex.run("https://cache.example.com", bad, NOW)
        failed = {(x["check"], x["target"]) for x in r["results"] if not x["ok"]}
        self.assertFalse(r["passed"])
        self.assertIn(("private_paths", "/debug/pprof/"), failed)
        self.assertIn(("private_paths", "/.git/config"), failed)
        self.assertIn(("headers", "/api/health"), failed)

    def test_expired_security_txt_and_broken_assets(self):
        bad = site({
            "/.well-known/security.txt": (200, {}, "Contact: mailto:a@example.com\nExpires: 2025-01-01T00:00:00Z\n"),
            "/assets/app.css": (404, {"content-type": "text/html"}, "nope"),
        })
        r = ex.run("https://cache.example.com", bad, NOW)
        failed = {x["check"] for x in r["results"] if not x["ok"]}
        self.assertEqual(failed, {"security_txt", "built_shell"})


if __name__ == "__main__":
    unittest.main()
