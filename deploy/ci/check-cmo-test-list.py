#!/usr/bin/env python3
"""CMO test list guard.

CI runs the engine Tcl tests through explicit `--single` lists in
deploy/ci/Dockerfile.server (stages `tcl` and `tcl-cmo`). This guard fails when
a Cache Me Outside test file exists but no stage runs it, or when a stage names
a test file that does not exist, so new CMO suites cannot silently skip CI.
"""
import pathlib
import re
import sys

DOCKERFILE = pathlib.Path("deploy/ci/Dockerfile.server")
TESTS = pathlib.Path("tests")

# Test files that belong to Cache Me Outside features (engine and modules).
CMO_PATTERNS = (
    "unit/cmo-*.tcl",
    "unit/cluster/cmo-*.tcl",
    "unit/crdt.tcl",
    "unit/forkless-snapshot.tcl",
    "unit/tiering.tcl",
    "unit/timeseries.tcl",
    "unit/type/path_hash.tcl",
    "unit/cluster/path_hash.tcl",
)


def listed_tests(text):
    return set(re.findall(r"--single\s+(\S+)", text))


def cmo_tests(root):
    found = set()
    for pattern in CMO_PATTERNS:
        for path in root.glob(pattern):
            found.add(path.relative_to(root).with_suffix("").as_posix())
    return found


def check(dockerfile_text, tests_root):
    problems = []
    listed = listed_tests(dockerfile_text)
    for name in sorted(cmo_tests(tests_root) - listed):
        problems.append("tests/%s.tcl is a CMO test but no Dockerfile.server stage runs it (add --single %s)" % (name, name))
    for name in sorted(listed):
        if not (tests_root / (name + ".tcl")).is_file():
            problems.append("Dockerfile.server runs --single %s but tests/%s.tcl does not exist" % (name, name))
    return problems


def main():
    problems = check(DOCKERFILE.read_text(), TESTS)
    if problems:
        print("\n".join(problems))
        return 1
    print("cmo test list ok: %d CMO test files, all run by deploy/ci/Dockerfile.server" % len(cmo_tests(TESTS)))
    return 0


if __name__ == "__main__":
    sys.exit(main())
