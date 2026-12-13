#!/usr/bin/env python3
"""Mirror cut-over check: GitGoat is the primary; the GitHub copy is code only.

Fails when any tracked file
* references the GitHub container registry,
* has a workflow that uses actions other than the pinned allow-list or calls
  the GitHub API, packages or releases,
* points a release, updater or deploy default somewhere other than GitGoat.
"""
import os
import re
import subprocess
import sys

REGISTRY = "ghcr" + ".io"  # split so this file does not trip its own check
SKIP = {"deploy/ci/check-mirror-cutover.py", "deploy/ci/test_check_mirror_cutover.py"}
ALLOWED_ACTIONS = {"actions/checkout", "actions/upload-artifact"}  # same list as check-workflows.py
# GITHUB_TOKEN is the runner's own automatic token on GitGoat Actions, and
# pinned public tool downloads are allowed; calling GitHub's API, uploads or
# package registry is not.
WORKFLOW_BANNED = [r"api\.github\.com", r"uploads\.github\.com", r"docker\.pkg\.github\.com", r"npm\.pkg\.github\.com"]
# file -> pattern that must be present (GitGoat-primary defaults)
REQUIRED = {
    "internal/cmo/selfupdate/selfupdate.go": r'DefaultBaseURL\s*=\s*"https://gitgoat\.io"',
    "integration/updater.py": r"gitgoat\.io",
    "deploy/prod/docker-compose.yml": r"gitgoat\.io/",
    ".github/workflows/cmo-release.yml": r"gitgoat|GITGOAT",
}


def tracked(root):
    out = subprocess.run(["git", "-C", root, "ls-files", "-z"], capture_output=True, check=True).stdout.decode()
    return [p for p in out.split("\0") if p]


def check(root, files=None):
    problems = []
    for rel in files if files is not None else tracked(root):
        if rel in SKIP:
            continue
        p = os.path.join(root, rel)
        if not os.path.isfile(p) or os.path.getsize(p) > 2 << 20:
            continue
        try:
            text = open(p, encoding="utf-8").read()
        except (UnicodeDecodeError, OSError):
            continue
        if REGISTRY in text:
            problems.append("%s references the GitHub container registry" % rel)
        if rel.startswith(".github/workflows/"):
            for m in re.finditer(r"uses:\s*([^@\s]+)@", text):
                if m.group(1) not in ALLOWED_ACTIONS:
                    problems.append("%s uses external action %s" % (rel, m.group(1)))
            for pat in WORKFLOW_BANNED:
                if re.search(pat, text):
                    problems.append("%s depends on GitHub services (%s)" % (rel, pat))
    for rel, pat in REQUIRED.items():
        p = os.path.join(root, rel)
        if not os.path.exists(p) or not re.search(pat, open(p, encoding="utf-8").read()):
            problems.append("%s must default to GitGoat" % rel)
    return problems


def main(argv=None):
    root = (argv or sys.argv[1:] or ["."])[0]
    problems = check(root)
    for p in problems:
        print("cut-over:", p)
    if problems:
        return 1
    print("mirror cut-over ok: no GitHub registry, Actions services or non-GitGoat release paths")
    return 0


if __name__ == "__main__":
    sys.exit(main())
