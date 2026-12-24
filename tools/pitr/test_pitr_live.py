"""Point-in-time restore of a real server's AOF directory (skips if not built)."""
import os
import sys
import time
import unittest

sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", "livetest"))
import cmo_live  # noqa: E402
import pitr  # noqa: E402


class Live(unittest.TestCase):
    def test_restore_to_a_point_in_time(self):
        src = cmo_live.Server("--appendonly", "yes", "--aof-timestamp-enabled", "yes",
                              "--appendfsync", "always", "--aof-use-rdb-preamble", "yes")
        with src:
            cmo_live.command(src.port, "SET", "before", "1")
            time.sleep(1.2)
            cut_at = int(time.time())
            time.sleep(1.2)
            cmo_live.command(src.port, "SET", "after", "2")
            cmo_live.command(src.port, "SET", "before", "changed")
        aofdir = os.path.join(src.dir, "appendonlydir")
        out = os.path.join(src.dir, "restored")
        pitr.restore(aofdir, out, cut_at)
        self.assertEqual(pitr.check(out), [])

        dst = cmo_live.Server("--appendonly", "yes", "--appenddirname", "restored")
        dst.dir = src.dir  # start on the restored copy
        with dst:
            self.assertEqual(cmo_live.command(dst.port, "GET", "before"), b"1")
            self.assertIsNone(cmo_live.command(dst.port, "GET", "after"))

    def test_check_reports_missing_files(self):
        d = cmo_live.Server().dir  # temp dir; no server needed
        os.makedirs(os.path.join(d, "x"))
        with open(os.path.join(d, "x", "a.aof.manifest"), "w") as f:
            f.write("file a.base.rdb seq 1 type b\n")
        problems = pitr.check(os.path.join(d, "x"))
        self.assertTrue(any("a.base.rdb" in p for p in problems))


if __name__ == "__main__":
    unittest.main()
