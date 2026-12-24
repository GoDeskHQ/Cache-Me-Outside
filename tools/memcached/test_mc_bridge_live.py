"""Memcached bridge against a real Cache Me Outside server (skips if not built)."""
import asyncio
import json
import os
import socket
import sys
import threading
import time
import unittest
import urllib.request

sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", "livetest"))
import cmo_live  # noqa: E402
import mc_bridge as M  # noqa: E402


class Live(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.srv = cmo_live.Server().start()
        cls.port = cmo_live.free_port()
        cls.hport = cmo_live.free_port()
        cfg = M.Config(listen="127.0.0.1:%d" % cls.port, upstream="127.0.0.1:%d" % cls.srv.port,
                       prefix="mc:", allow_flush=True, auth=None, health_listen="127.0.0.1:%d" % cls.hport)
        cls.loop = asyncio.new_event_loop()
        threading.Thread(target=cls.loop.run_until_complete, args=(M.serve(cfg),), daemon=True).start()
        deadline = time.time() + 5
        while time.time() < deadline:
            try:
                socket.create_connection(("127.0.0.1", cls.port), timeout=1).close()
                break
            except OSError:
                time.sleep(0.05)

    @classmethod
    def tearDownClass(cls):
        cls.srv.stop()

    def talk(self, payload, until=b"\r\n"):
        with socket.create_connection(("127.0.0.1", self.port), timeout=5) as s:
            s.sendall(payload)
            buf = b""
            while not buf.endswith(until):
                chunk = s.recv(65536)
                if not chunk:
                    break
                buf += chunk
            return buf

    def test_set_get_flags_and_upstream_key(self):
        self.assertEqual(self.talk(b"set k1 42 0 5\r\nhello\r\n"), b"STORED\r\n")
        self.assertEqual(self.talk(b"get k1\r\n", b"END\r\n"), b"VALUE k1 42 5\r\nhello\r\nEND\r\n")
        self.assertEqual(cmo_live.command(self.srv.port, "GET", "mc:k1"), b"hello")

    def test_add_replace_append_incr_delete_touch(self):
        self.talk(b"delete c\r\n")
        self.assertEqual(self.talk(b"replace c 0 0 1\r\n1\r\n"), b"NOT_STORED\r\n")
        self.assertEqual(self.talk(b"add c 0 0 1\r\n1\r\n"), b"STORED\r\n")
        self.assertEqual(self.talk(b"add c 0 0 1\r\n2\r\n"), b"NOT_STORED\r\n")
        self.assertEqual(self.talk(b"append c 0 0 1\r\n0\r\n"), b"STORED\r\n")
        self.assertEqual(self.talk(b"incr c 5\r\n"), b"15\r\n")
        self.assertEqual(self.talk(b"decr c 20\r\n"), b"0\r\n")
        self.assertEqual(self.talk(b"touch c 100\r\n"), b"TOUCHED\r\n")
        self.assertGreater(cmo_live.command(self.srv.port, "TTL", "mc:c"), 0)
        self.assertEqual(self.talk(b"delete c\r\n"), b"DELETED\r\n")
        self.assertEqual(self.talk(b"delete c\r\n"), b"NOT_FOUND\r\n")

    def test_expiry_and_version(self):
        self.assertEqual(self.talk(b"set e 0 1 1\r\nx\r\n"), b"STORED\r\n")
        self.assertGreater(cmo_live.command(self.srv.port, "PTTL", "mc:e"), 0)
        self.assertTrue(self.talk(b"version\r\n").startswith(b"VERSION "))

    def test_health_endpoint(self):
        with urllib.request.urlopen("http://127.0.0.1:%d/health" % self.hport, timeout=5) as r:
            body = json.loads(r.read())
        self.assertEqual(r.status, 200)
        self.assertTrue(body["ok"])
        self.assertTrue(body["upstream"])


if __name__ == "__main__":
    unittest.main()
