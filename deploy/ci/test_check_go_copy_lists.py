import importlib.util
import os
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location("ccl", os.path.join(HERE, "check-go-copy-lists.py"))
ccl = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ccl)


def write(root, rel, body):
    p = os.path.join(root, rel)
    os.makedirs(os.path.dirname(p), exist_ok=True)
    with open(p, "w") as f:
        f.write(body)


class CopyListTest(unittest.TestCase):
    def tree(self, dockerfile):
        root = tempfile.mkdtemp()
        write(root, "go.mod", "module example.com/m\n\ngo 1.22\n")
        write(root, "cmd/srv/main.go", 'package main\n\nimport (\n\t"fmt"\n\t"example.com/m/internal/api"\n)\n\nfunc main() { fmt.Println(api.X) }\n')
        write(root, "internal/api/api.go", 'package api\n\nimport "example.com/m/internal/util"\n\nvar X = util.Y\n')
        write(root, "internal/api/api_test.go", 'package api\n\nimport _ "example.com/m/internal/testkit"\n')
        write(root, "internal/util/util.go", "package util\n\nvar Y = 1\n")
        write(root, "internal/testkit/kit.go", "package testkit\n")
        write(root, "deploy/cmod/Dockerfile", dockerfile)
        return root

    def test_missing_transitive_package(self):
        root = self.tree("FROM golang AS build\nCOPY cmd/srv ./cmd/srv\nCOPY internal/api ./internal/api\nRUN go build ./cmd/srv\n")
        probs = ccl.check(root)
        self.assertEqual(len(probs), 1)
        self.assertIn("internal/util", probs[0])

    def test_test_imports_needed_when_testing(self):
        root = self.tree("FROM golang AS t\nCOPY cmd/srv ./cmd/srv\nCOPY internal/api ./internal/api\nCOPY internal/util ./internal/util\nRUN go vet ./... && go test ./...\n")
        probs = ccl.check(root)
        self.assertTrue(any("internal/testkit" in p for p in probs), probs)

    def test_complete_stage_passes(self):
        root = self.tree("FROM golang AS build\nCOPY go.mod ./\nCOPY cmd/srv ./cmd/srv\nCOPY internal/api ./internal/api\nCOPY internal/util ./internal/util\nRUN go build \\\n  ./cmd/srv\nFROM scratch\nCOPY --from=build /out /out\n")
        self.assertEqual(ccl.check(root), [])

    def test_dockerignore_allowlist(self):
        root = self.tree("FROM golang AS build\nCOPY cmd/srv ./cmd/srv\nCOPY internal/api ./internal/api\nCOPY internal/util ./internal/util\nRUN go build ./cmd/srv\n")
        write(root, "deploy/cmod/Dockerfile.dockerignore", "*\n!go.mod\n!cmd/srv/**\n!internal/api/**\n")
        probs = ccl.check(root)
        self.assertTrue(any("excluded" in p and "internal/util" in p for p in probs), probs)

    def test_repository_is_clean(self):
        root = os.path.abspath(os.path.join(HERE, "..", ".."))
        self.assertEqual(ccl.check(root), [])


if __name__ == "__main__":
    unittest.main()
