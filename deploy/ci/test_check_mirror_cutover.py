import importlib.util
import os
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location("cut", os.path.join(HERE, "check-mirror-cutover.py"))
cut = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cut)


def tree(files):
    root = tempfile.mkdtemp()
    base = {
        "internal/cmo/selfupdate/selfupdate.go": 'const DefaultBaseURL = "https://gitgoat.io"\n',
        "integration/updater.py": 'BASE = "https://gitgoat.io"\n',
        "deploy/prod/docker-compose.yml": "image: gitgoat.io/org/cmod:latest\n",
        ".github/workflows/cmo-release.yml": "env:\n  GITGOAT_URL: https://gitgoat.io\njobs: {}\n",
    }
    base.update(files)
    for rel, body in base.items():
        p = os.path.join(root, rel)
        os.makedirs(os.path.dirname(p), exist_ok=True)
        open(p, "w").write(body)
    return root, list(base)


class CutoverTest(unittest.TestCase):
    def test_clean(self):
        root, files = tree({".github/workflows/ci.yml": "steps:\n  - uses: actions/checkout@abc123\n"})
        self.assertEqual(cut.check(root, files), [])

    def test_registry_action_and_api(self):
        root, files = tree({
            "deploy/x.yml": "image: " + cut.REGISTRY + "/org/img:1\n",
            ".github/workflows/ci.yml": "steps:\n  - uses: docker/login-action@v3\n  - run: curl https://api.github.com/repos\n",
        })
        probs = cut.check(root, files)
        self.assertEqual(len(probs), 3, probs)

    def test_updater_must_default_to_gitgoat(self):
        root, files = tree({"internal/cmo/selfupdate/selfupdate.go": 'const DefaultBaseURL = "https://example.com"\n'})
        self.assertTrue(any("must default to GitGoat" in p for p in cut.check(root, files)))

    def test_repository_is_clean(self):
        root = os.path.abspath(os.path.join(HERE, "..", ".."))
        self.assertEqual(cut.check(root), [])


if __name__ == "__main__":
    unittest.main()
