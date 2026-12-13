#!/usr/bin/env python3
"""Fail when a Dockerfile stage builds Go code without copying a package it needs.

For every stage in the listed Dockerfiles that copies cmd/<name> folders, the
script walks the Go imports of those commands (and of their tests when the
stage runs go test or go vet) inside this module and checks that each needed
internal/<pkg> or cmd/<name> folder is copied into that stage, and, when the
Dockerfile has its own allow-list .dockerignore, re-included there too.
"""
import os
import re
import sys

DOCKERFILES = ["deploy/ci/Dockerfile.server", "deploy/cmod/Dockerfile", "deploy/agent/Dockerfile"]
IMPORT_RE = re.compile(r'"([^"]+)"')


def module_path(root):
    with open(os.path.join(root, "go.mod")) as f:
        for line in f:
            if line.startswith("module "):
                return line.split()[1].strip()
    raise SystemExit("go.mod has no module line")


def imports_of(root, pkg_dir, module, with_tests):
    """Module-local import paths (relative folders) used by one package folder."""
    out = set()
    full = os.path.join(root, pkg_dir)
    if not os.path.isdir(full):
        return out
    for name in os.listdir(full):
        if not name.endswith(".go") or (name.endswith("_test.go") and not with_tests):
            continue
        src = open(os.path.join(full, name), encoding="utf-8").read()
        for block in re.findall(r"^import\s*\((.*?)^\)", src, re.S | re.M) + re.findall(r'^import\s+(?:\w+\s+)?("[^"]+")', src, re.M):
            for path in IMPORT_RE.findall(block):
                if path.startswith(module + "/"):
                    out.add(path[len(module) + 1:])
    return out


def closure(root, module, starts, with_tests):
    seen, todo = set(), list(starts)
    while todo:
        p = todo.pop()
        if p in seen:
            continue
        seen.add(p)
        todo.extend(imports_of(root, p, module, with_tests) - seen)
        if with_tests:  # go test ./... also covers sub-packages of copied folders
            full = os.path.join(root, p)
            for sub in sorted(os.listdir(full)) if os.path.isdir(full) else []:
                if os.path.isdir(os.path.join(full, sub)):
                    todo.append(p + "/" + sub)
    return seen


def stages(text):
    """Yield (stage name, COPY sources, RUN text) for each FROM block."""
    cur = None
    for raw in re.sub(r"\\\n", " ", text).splitlines():
        line = raw.strip()
        m = re.match(r"(?i)FROM\s+\S+(?:\s+AS\s+(\S+))?", line)
        if m:
            if cur:
                yield cur
            cur = {"name": m.group(1) or "(unnamed)", "copies": [], "run": ""}
            continue
        if cur is None:
            continue
        m = re.match(r"(?i)COPY\s+(.*)", line)
        if m and "--from=" not in line:
            parts = [p for p in m.group(1).split() if not p.startswith("--")]
            cur["copies"].extend(parts[:-1])
        elif re.match(r"(?i)RUN\s", line):
            cur["run"] += " " + line
    if cur:
        yield cur


def covered(folder, copies):
    for c in copies:
        c = c.rstrip("/").lstrip("./")
        if c in ("", "."):
            return True
        if folder == c or folder.startswith(c + "/"):
            return True
    return False


def allowlist(dockerfile, root):
    p = os.path.join(root, dockerfile + ".dockerignore")
    if not os.path.exists(p):
        return None
    lines = [l.strip() for l in open(p) if l.strip() and not l.startswith("#")]
    if "*" not in lines and "**" not in lines:
        return None
    return [l[1:].rstrip("*").rstrip("/") for l in lines if l.startswith("!")]


def check(root):
    module = module_path(root)
    problems = []
    for df in DOCKERFILES:
        path = os.path.join(root, df)
        if not os.path.exists(path):
            continue
        allowed = allowlist(df, root)
        for st in stages(open(path).read()):
            cmds = [c.rstrip("/").lstrip("./") for c in st["copies"] if c.rstrip("/").lstrip("./").startswith("cmd/")]
            if not cmds or "go " not in st["run"]:
                continue
            with_tests = "go test" in st["run"] or "go vet" in st["run"]
            need = closure(root, module, cmds, with_tests)
            for folder in sorted(need):
                if not os.path.isdir(os.path.join(root, folder)):
                    continue
                if not covered(folder, st["copies"]):
                    problems.append("%s stage %s: %s is imported but not copied" % (df, st["name"], folder))
                elif allowed is not None and not any(folder == a or folder.startswith(a + "/") for a in allowed):
                    problems.append("%s.dockerignore: %s is copied but excluded from the build context" % (df, folder))
    return problems


def main(argv=None):
    root = (argv or sys.argv[1:] or ["."])[0]
    problems = check(root)
    for p in problems:
        print("copy-list:", p)
    if problems:
        return 1
    print("go copy lists ok:", ", ".join(d for d in DOCKERFILES if os.path.exists(os.path.join(root, d))))
    return 0


if __name__ == "__main__":
    sys.exit(main())
