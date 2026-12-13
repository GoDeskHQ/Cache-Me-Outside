#!/usr/bin/env python3
"""Branding guard for the public repository.

Cache Me Outside ships under its own name. This check fails when outside
logos, badges or links creep back into the files people read first (README,
docs, site, deploy, packaging, workflows). Source code under src/, deps/,
tests/ and utils/ is not scanned: it keeps its BSD-3-Clause copyright headers
and its upstream file and identifier names for compatibility.

It also keeps the image inventory closed: the only image file in the tree is
the placeholder favicon until a real logo package is committed.
"""
import os
import re
import subprocess
import sys

IMAGE_ALLOWLIST = {"site/static/favicon.svg"}
IMAGE_EXT = (".png", ".jpg", ".jpeg", ".gif", ".svg", ".ico", ".webp", ".bmp", ".avif")

SCAN_PREFIXES = (
    "README.md", "CONTRIBUTING.md", "SECURITY.md", "CODE_OF_CONDUCT.md", "AGENTS.md",
    "DEVELOPMENT_GUIDE.md", "00-RELEASENOTES", "Dockerfile", "valkey.conf", "sentinel.conf",
    "docs/", "design-docs/", "site/", "deploy/", "packaging/", "sdk/", "terraform/",
    ".github/", "cmake/",
)
# Files that explain this check or hold the rules themselves.
SKIP = {"deploy/ci/check-branding.py", "docs/PLAN-2026-12.md", "Dockerfile.modules"}
# Competitor research is allowed to name and link products it compares against.
SKIP_PREFIXES = ("docs/cache-me-outside/rea-feature-plan.md", "docs/research/")

FORBIDDEN = [
    (re.compile(r"shields\.io|img\.shields|badge\.svg|codecov\.io|coveralls\.io|scorecard\.dev|bestpractices\.(dev|coreinfrastructure)", re.I), "third-party badge"),
    (re.compile(r"valkey\.io|redis\.io|redis\.com|valkey-io/|github\.com/redis|linuxfoundation\.org|lfx\.", re.I), "outside project link"),
    (re.compile(r"!\[[^\]]*\]\(\s*https?://", re.I), "externally hosted markdown image"),
    (re.compile(r"<img\b[^>]*\bsrc=[\"']https?://", re.I), "externally hosted html image"),
    (re.compile(r"\bLinux Foundation\b|\bValkey (project|community|team|contributors?)\b", re.I), "outside project name used as branding"),
]


def tracked():
    out = subprocess.run(["git", "ls-files", "-z"], check=True, capture_output=True).stdout
    return [p for p in out.decode().split("\0") if p]


problems = []
files = tracked()

for path in files:
    if path.lower().endswith(IMAGE_EXT) and path not in IMAGE_ALLOWLIST:
        problems.append("%s: image file is not in the allowlist" % path)

for path in files:
    if path in SKIP or path.startswith(SKIP_PREFIXES) or not path.startswith(SCAN_PREFIXES):
        continue
    if path.lower().endswith(IMAGE_EXT) or not os.path.isfile(path):
        continue
    try:
        with open(path, encoding="utf-8") as fh:
            lines = fh.read().splitlines()
    except (UnicodeDecodeError, OSError):
        continue
    for n, line in enumerate(lines, 1):
        for rx, why in FORBIDDEN:
            if rx.search(line):
                problems.append("%s:%d: %s: %s" % (path, n, why, line.strip()[:100]))

if problems:
    print("\n".join(problems))
    print("%d branding problem(s)" % len(problems))
    sys.exit(1)
print("branding ok: %d tracked files, images limited to %s" % (len(files), ", ".join(sorted(IMAGE_ALLOWLIST))))
