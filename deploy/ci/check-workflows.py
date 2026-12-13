#!/usr/bin/env python3
"""Workflow allowlist guard.

CI runs on GitGoat. Only the workflows listed here may exist under
.github/workflows, so an upstream merge cannot quietly bring back dozens of
inherited jobs that need GitHub-only services (hosted secrets, org checks,
third-party scanners, package registries).
"""
import pathlib
import re
import sys

ALLOWED_FILES = {"cmo-ci.yml", "cmo-extended.yml"}
ALLOWED_USES = ("actions/checkout@", "actions/upload-artifact@")
FORBIDDEN = [
    (re.compile(r"github\.repository\s*==", re.I), "repository-name condition"),
    (re.compile(r"ghcr\.io", re.I), "GitHub container registry"),
    (re.compile(r"secrets\.(?!GITHUB_TOKEN)", re.I), "repository secret"),
    (re.compile(r"codecov|coverity|scorecard|codeql|dependabot", re.I), "third-party scanner"),
]

root = pathlib.Path(".github/workflows")
problems = []
for path in sorted(root.iterdir()):
    if path.name not in ALLOWED_FILES:
        problems.append("%s: workflow is not in the allowlist (park it in .github/workflows-disabled)" % path)
        continue
    text = path.read_text()
    for n, line in enumerate(text.splitlines(), 1):
        stripped = line.strip()
        m = re.match(r"-?\s*uses:\s*(\S+)", stripped)
        if m and not m.group(1).startswith(ALLOWED_USES) and not m.group(1).startswith("./"):
            problems.append("%s:%d: action is not allowed: %s" % (path, n, m.group(1)))
        if stripped.startswith("#"):
            continue
        for rx, why in FORBIDDEN:
            if rx.search(line):
                problems.append("%s:%d: %s: %s" % (path, n, why, stripped[:90]))
for name in sorted(ALLOWED_FILES):
    if not (root / name).exists():
        problems.append("%s is missing" % (root / name))

if problems:
    print("\n".join(problems))
    sys.exit(1)
print("workflows ok: " + ", ".join(sorted(p.name for p in root.iterdir())))
