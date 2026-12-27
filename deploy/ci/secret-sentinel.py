#!/usr/bin/env python3
"""GoDesk Secret Sentinel (clean-room): fail CI when a credential is committed.

Scans tracked text files for private keys, cloud/provider access keys and
Cache Me Outside bearer tokens that carry a real-looking secret body. Test
fixtures may opt out line by line with the marker "secret-sentinel: allow".
Findings print the file and line only; the matched value is never printed.
"""
import re
import subprocess
import sys

PATTERNS = [
    ("private key", re.compile(r"-----BEGIN (?:RSA |EC |OPENSSH |DSA |ENCRYPTED )?PRIVATE KEY-----")),
    ("cloud access key id", re.compile(r"\b(?:AKIA|ASIA)[0-9A-Z]{16}\b")),
    ("provider token", re.compile(r"\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{36}\b|\bgithub_pat_[A-Za-z0-9_]{40,}")),
    ("chat bot token", re.compile(r"\bxox[baprs]-[A-Za-z0-9-]{20,}")),
    ("payment live secret", re.compile(r"\b[sr]k_live_[A-Za-z0-9]{20,}")),
    ("Cache Me Outside token", re.compile(r"\bcmo_(?:pat|adm|oat|ort)_[A-Za-z0-9_-]{40,}")),
]
SKIP_PREFIX = ("deps/", "web/package-lock.json", "desktop/package-lock.json")

files = subprocess.run(["git", "ls-files"], capture_output=True, text=True, check=True).stdout.split("\n")
problems = []
scanned = 0
for f in files:
    if not f or f.startswith(SKIP_PREFIX) or f == "deploy/ci/secret-sentinel.py":
        continue
    try:
        text = open(f, encoding="utf-8").read()
    except (UnicodeDecodeError, IsADirectoryError, FileNotFoundError):
        continue
    scanned += 1
    for n, line in enumerate(text.splitlines(), 1):
        if "secret-sentinel: allow" in line or "EXAMPLEKEY" in line or "AKIAIOSFODNN7EXAMPLE" in line:
            continue
        for name, rx in PATTERNS:
            if rx.search(line):
                problems.append("%s:%d: possible %s" % (f, n, name))
for p in problems:
    print("secret-sentinel:", p)
print("secret-sentinel: %d files scanned, %d findings" % (scanned, len(problems)))
sys.exit(1 if problems else 0)
