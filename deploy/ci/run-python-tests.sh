#!/usr/bin/env bash
# Run every Python helper test (tools/, site/, integration/, deploy/ci/, sdk/python) and report all failures.
set -u
cd "$(dirname "$0")/../.." || exit 1
fail=0; total=0
mapfile -t tests < <(git ls-files 'tools/**/test_*.py' 'site/test_*.py' 'integration/test_*.py' 'deploy/ci/test_*.py' 'sdk/python/tests/test_*.py' | sort)
for t in "${tests[@]}"; do
    total=$((total + 1))
    dir="$(dirname "$t")"
    base="$(basename "$t")"
    extra=""
    case "$t" in sdk/python/tests/*) extra="$(pwd)/sdk/python" ;; esac
    if (cd "$dir" && PYTHONPATH="${extra}:${PYTHONPATH:-}" timeout 300 python3 "$base" >/tmp/cmo-pytest.log 2>&1); then
        echo "ok    $t"
    else
        echo "FAIL  $t"; sed 's/^/      /' /tmp/cmo-pytest.log | tail -15
        fail=$((fail + 1))
    fi
done
echo "python helper tests: ${total} files, ${fail} failed"
exit $((fail > 0 ? 1 : 0))
