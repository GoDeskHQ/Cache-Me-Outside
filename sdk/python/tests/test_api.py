import json
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer

from cachemeoutside.api import APIError, Client

SEEN = []
ROUTES = {
    ("POST", "/api/memory/banks"): (201, {"name": "proj"}),
    ("POST", "/api/memory/banks/proj/memories"): (201, {"memory": {"id": "m2"}, "superseded": "m1", "duplicate": False}),
    ("GET", "/api/memory/banks/proj/memories"): (200, {"memories": [{"id": "m2", "score": 2}]}),
    ("GET", "/api/memory/banks/proj/brief"): (200, {"status": {"content": "green"}, "counts": {"decision": 1}}),
    ("DELETE", "/api/memory/banks/proj/memories/m2"): (204, None),
    ("POST", "/api/memory/banks/proj/checkpoints"): (201, {"id": "c1"}),
    ("POST", "/api/memory/banks/proj/checkpoints/c1/restore"): (200, {"restored": 2, "retired": 1}),
    ("POST", "/api/instances/i1/snapshots"): (202, {"id": "s1", "status": "requested"}),
}


class H(BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass

    def handle_any(self):
        n = int(self.headers.get("Content-Length") or 0)
        body = json.loads(self.rfile.read(n)) if n else None
        SEEN.append((self.command, self.path, body))
        if self.headers.get("Authorization") != "Bearer tok":
            code, out = 401, {"error": "authentication required"}
        else:
            code, out = ROUTES.get((self.command, self.path.split("?")[0]), (404, {"error": "not found"}))
        self.send_response(code)
        self.end_headers()
        if out is not None:
            self.wfile.write(json.dumps(out).encode())

    do_GET = do_POST = do_DELETE = handle_any


class ClientTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.srv = HTTPServer(("127.0.0.1", 0), H)
        threading.Thread(target=cls.srv.serve_forever, daemon=True).start()
        cls.base = "http://127.0.0.1:%d/" % cls.srv.server_address[1]

    @classmethod
    def tearDownClass(cls):
        cls.srv.shutdown()

    def test_memory_flow(self):
        c = Client(self.base, "tok")
        c.create_bank("proj", 30)
        r = c.remember("proj", "decision", "Postgres", key="db", tags=["infra"])
        self.assertEqual(r["superseded"], "m1")
        self.assertEqual(SEEN[-1][2], {"kind": "decision", "content": "Postgres", "key": "db", "tags": ["infra"]})
        self.assertEqual(c.recall("proj", "postgres", kind="decision", as_of=10, limit=5)[0]["score"], 2)
        self.assertEqual(SEEN[-1][1], "/api/memory/banks/proj/memories?as_of=10&kind=decision&limit=5&q=postgres")
        self.assertEqual(c.brief("proj", "s1")["counts"]["decision"], 1)
        self.assertIsNone(c.forget("proj", "m2"))
        self.assertEqual(c.checkpoint("proj", "before"), "c1")
        self.assertEqual(c.restore("proj", "c1"), {"restored": 2, "retired": 1})
        self.assertEqual(c.request_snapshot("i1")["status"], "requested")

    def test_errors(self):
        with self.assertRaises(APIError) as e:
            Client(self.base, "bad").instances()
        self.assertEqual((e.exception.status, e.exception.message), (401, "authentication required"))
        with self.assertRaises(APIError) as e:
            Client(self.base, "tok").instances()
        self.assertEqual(e.exception.status, 404)


if __name__ == "__main__":
    unittest.main()
