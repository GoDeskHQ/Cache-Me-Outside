import importlib.util
import os
import pathlib
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location("cctl", os.path.join(HERE, "check-cmo-test-list.py"))
cctl = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cctl)


def tests_tree(*names):
    root = pathlib.Path(tempfile.mkdtemp())
    for name in names:
        p = root / (name + ".tcl")
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text("# test\n")
    return root


DOCKERFILE = """FROM build AS tcl
RUN ./runtest --dump-logs \\
        --single unit/auth \\
        --single unit/cmo-version
FROM build AS tcl-cmo
RUN ./runtest --dump-logs \\
        --single unit/crdt \\
        --single unit/cluster/cmo-slot-commands
"""


class CmoTestListTest(unittest.TestCase):
    def test_all_listed(self):
        root = tests_tree("unit/auth", "unit/cmo-version", "unit/crdt", "unit/cluster/cmo-slot-commands", "unit/type/list")
        self.assertEqual(cctl.check(DOCKERFILE, root), [])

    def test_new_cmo_test_not_listed(self):
        root = tests_tree("unit/auth", "unit/cmo-version", "unit/crdt", "unit/cluster/cmo-slot-commands", "unit/cmo-new-thing")
        probs = cctl.check(DOCKERFILE, root)
        self.assertEqual(len(probs), 1)
        self.assertIn("unit/cmo-new-thing", probs[0])

    def test_listed_file_missing(self):
        root = tests_tree("unit/auth", "unit/cmo-version", "unit/crdt")
        probs = cctl.check(DOCKERFILE, root)
        self.assertEqual(len(probs), 1)
        self.assertIn("unit/cluster/cmo-slot-commands", probs[0])

    def test_upstream_tests_need_not_be_listed(self):
        root = tests_tree("unit/auth", "unit/cmo-version", "unit/crdt", "unit/cluster/cmo-slot-commands", "unit/type/hash", "integration/rdb")
        self.assertEqual(cctl.check(DOCKERFILE, root), [])

    def test_repository_dockerfile(self):
        repo = pathlib.Path(HERE).parent.parent
        self.assertEqual(cctl.check((repo / "deploy/ci/Dockerfile.server").read_text(), repo / "tests"), [])


if __name__ == "__main__":
    unittest.main()
