"""REST service against a real Cache Me Outside server (skips if not built)."""
import base64
import json
import os
import sys
import threading
import unittest
import urllib.error
import urllib.request
from http.server import ThreadingHTTPServer

sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", "livetest"))
import cmo_live  # noqa: E402
import cmo_rest as R  # noqa: E402


class Live(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.srv = cmo_live.Server().start()
        cmo_live.command(cls.srv.port, "ACL", "SETUSER", "app", "on", ">pw", "~*", "+@all", "-@dangerous")
        cls.http = ThreadingHTTPServer(("127.0.0.1", 0), R.Handler)
        R.Handler.upstream = "127.0.0.1:%d" % cls.srv.port
        R.Handler.allow_default = False
        cls.base = "http://127.0.0.1:%d" % cls.http.server_address[1]
        threading.Thread(target=cls.http.serve_forever, daemon=True).start()
        cls.key = base64.urlsafe_b64encode(b"app:pw").decode().rstrip("=")

    @classmethod
    def tearDownClass(cls):
        cls.http.shutdown()
        cls.srv.stop()

    def req(self, method, path, body=None, key=None):
        r = urllib.request.Request(self.base + path, method=method,
                                   data=None if body is None else json.dumps(body).encode())
        if key is not False:
            r.add_header("Authorization", "Bearer " + (key or self.key))
        try:
            with urllib.request.urlopen(r, timeout=10) as resp:
                return resp.status, json.loads(resp.read())
        except urllib.error.HTTPError as e:
            return e.code, json.loads(e.read())

    def test_command_pipeline_and_path(self):
        self.assertEqual(self.req("POST", "/", ["SET", "rk", "v1"]), (200, {"result": "OK"}))
        self.assertEqual(self.req("GET", "/GET/rk"), (200, {"result": "v1"}))
        code, res = self.req("POST", "/pipeline", [["INCR", "n"], ["INCRBY", "n", 4], ["GET", "n"]])
        self.assertEqual(code, 200)
        self.assertEqual(res, [{"result": 1}, {"result": 5}, {"result": "5"}])

    def test_errors_auth_and_acl(self):
        self.assertEqual(self.req("POST", "/", ["GET", "x"], key=False)[0], 401)
        bad = base64.urlsafe_b64encode(b"app:nope").decode()
        self.assertEqual(self.req("POST", "/", ["GET", "x"], key=bad)[0], 401)
        self.assertEqual(self.req("POST", "/", ["BLPOP", "q", 0])[0], 400)
        code, res = self.req("POST", "/", ["FLUSHALL"])
        self.assertEqual(code, 400)
        self.assertIn("NOPERM", res["error"])
        code, res = self.req("POST", "/", ["INCR", "rk"])
        self.assertEqual(code, 400)

    def test_health_and_ready(self):
        self.assertEqual(self.req("GET", "/health", key=False), (200, {"ok": True}))
        code, res = self.req("GET", "/ready", key=False)
        self.assertEqual(code, 200)
        self.assertTrue(res["ok"])

    def test_ready_reports_unreachable_upstream(self):
        old = R.Handler.upstream
        R.Handler.upstream = "127.0.0.1:%d" % cmo_live.free_port()
        try:
            code, res = self.req("GET", "/ready", key=False)
        finally:
            R.Handler.upstream = old
        self.assertEqual(code, 503)
        self.assertFalse(res["ok"])


if __name__ == "__main__":
    unittest.main()
