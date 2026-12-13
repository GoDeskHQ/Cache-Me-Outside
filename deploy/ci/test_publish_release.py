import importlib.util
import json
import os
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

HERE = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location("publish_release", os.path.join(HERE, "publish-release.py"))
pr = importlib.util.module_from_spec(spec)
spec.loader.exec_module(pr)


class Fake(BaseHTTPRequestHandler):
    releases = {}
    calls = []
    auth = []

    def reply(self, code, body=None):
        raw = json.dumps(body).encode() if body is not None else b""
        self.send_response(code)
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def do_GET(self):
        Fake.calls.append("GET " + self.path)
        Fake.auth.append(self.headers.get("Authorization"))
        tag = self.path.rsplit("/", 1)[-1]
        rel = Fake.releases.get(tag)
        self.reply(200, rel) if rel else self.reply(404, {"message": "not found"})

    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(n)
        Fake.calls.append("POST " + self.path)
        if self.path.endswith("/releases"):
            d = json.loads(body)
            rel = {"id": 7, "tag_name": d["tag_name"], "prerelease": d["prerelease"], "assets": []}
            Fake.releases[d["tag_name"]] = rel
            self.reply(201, rel)
        else:
            name = self.path.split("name=")[1]
            for rel in Fake.releases.values():
                rel["assets"].append({"id": len(rel["assets"]) + 100, "name": name})
            self.reply(201, {"name": name})

    def do_DELETE(self):
        Fake.calls.append("DELETE " + self.path)
        self.reply(204)

    def log_message(self, *a):
        pass


class Publish(unittest.TestCase):
    def setUp(self):
        Fake.releases, Fake.calls, Fake.auth = {}, [], []
        self.httpd = ThreadingHTTPServer(("127.0.0.1", 0), Fake)
        threading.Thread(target=self.httpd.serve_forever, daemon=True).start()
        self.api = pr.API("http://127.0.0.1:%d" % self.httpd.server_address[1], "acme/cmo", "tok_fake_1")
        self.dir = tempfile.mkdtemp()
        for name in ("cmo_linux_amd64", "SHA256SUMS"):
            with open(os.path.join(self.dir, name), "w") as fh:
                fh.write(name)

    def tearDown(self):
        self.httpd.shutdown()
        self.httpd.server_close()

    def test_creates_then_reuses_and_replaces_assets(self):
        pr.publish(self.api, "v1.2.3", "abc", self.dir)
        self.assertIn("POST /api/v1/repos/acme/cmo/releases", Fake.calls)
        self.assertEqual(set(a["name"] for a in Fake.releases["v1.2.3"]["assets"]), {"cmo_linux_amd64", "SHA256SUMS"})
        self.assertTrue(all(a == "token tok_fake_1" for a in Fake.auth))
        Fake.calls = []
        pr.publish(self.api, "v1.2.3", "abc", self.dir)
        self.assertFalse(any(c.endswith("/releases") for c in Fake.calls))
        self.assertTrue(any(c.startswith("DELETE ") for c in Fake.calls))

    def test_prerelease_and_validation(self):
        pr.publish(self.api, "v2.0.0-rc.1", "abc", self.dir)
        self.assertTrue(Fake.releases["v2.0.0-rc.1"]["prerelease"])
        with self.assertRaises(SystemExit):
            pr.publish(self.api, "latest", "abc", self.dir)
        os.remove(os.path.join(self.dir, "SHA256SUMS"))
        with self.assertRaises(SystemExit):
            pr.publish(self.api, "v1.0.0", "abc", self.dir)
        with self.assertRaises(SystemExit):
            pr.API("http://releases.example", "acme/cmo", "t")


if __name__ == "__main__":
    unittest.main()
