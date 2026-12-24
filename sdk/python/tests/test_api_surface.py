"""Every SDK implements every operation in sdk/api-surface.json."""
import json
import os
import re
import sys
import unittest

HERE = os.path.abspath(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", ".."))
sys.path.insert(0, os.path.join(HERE, "python"))

from cachemeoutside import api as pyapi  # noqa: E402


def camel(s):
    head, *rest = s.split("_")
    return head + "".join(w.title() for w in rest)


def pascal(s):
    return "".join(w.title() for w in s.split("_"))


class Surface(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        with open(os.path.join(HERE, "api-surface.json")) as f:
            cls.ops = [o["id"] for o in json.load(f)["operations"]]

    def test_python(self):
        missing = [o for o in self.ops if not callable(getattr(pyapi.Client, o, None))]
        self.assertEqual(missing, [])

    def test_node(self):
        with open(os.path.join(HERE, "node", "api.js")) as f:
            src = f.read()
        missing = [o for o in self.ops if not re.search(r"^\s*(async\s+)?%s\(" % camel(o), src, re.M)]
        self.assertEqual(missing, [])

    def test_go(self):
        with open(os.path.join(HERE, "go", "client.go")) as f:
            src = f.read()
        missing = [o for o in self.ops if "func (c *Client) %s(" % pascal(o) not in src]
        self.assertEqual(missing, [])


if __name__ == "__main__":
    unittest.main()
