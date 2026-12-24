#!/usr/bin/env bash
# Memory-only vs hybrid SSD benchmark on local binaries (no containers).
#
# Starts two servers from ./src (one plain, one with cmo-hybrid-enabled), loads
# the same data set, runs valkey-benchmark against each and writes a CSV-style
# summary with throughput and p50/p99 latency per test.
#
#   deploy/bench-hybrid.sh                     # defaults
#   CMO_BENCH_REQUESTS=50000 CMO_BENCH_VALUE=16384 deploy/bench-hybrid.sh
#
# Settings (environment):
#   CMO_BENCH_REQUESTS  requests per test (default 100000)
#   CMO_BENCH_CLIENTS   parallel clients (default 50)
#   CMO_BENCH_KEYS      key space for random keys (default 10000)
#   CMO_BENCH_VALUE     string value size in bytes (default 8192, spills to flash)
#   CMO_BENCH_PORT      first port (default 21800; the hybrid server uses +1)
#   CMO_BENCH_OUT       output file (default deploy/results/bench-hybrid-<utc>.csv)
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
SRV="$ROOT/src/valkey-server"
CLI="$ROOT/src/valkey-cli"
BENCH="$ROOT/src/valkey-benchmark"
REQ=${CMO_BENCH_REQUESTS:-100000}
CLIENTS=${CMO_BENCH_CLIENTS:-50}
KEYS=${CMO_BENCH_KEYS:-10000}
VALUE=${CMO_BENCH_VALUE:-8192}
PORT=${CMO_BENCH_PORT:-21800}
STAMP=$(date -u +%Y%m%dT%H%M%SZ)
OUT=${CMO_BENCH_OUT:-"$ROOT/deploy/results/bench-hybrid-$STAMP.csv"}
WORK=$(mktemp -d)
mkdir -p "$(dirname "$OUT")"

for b in "$SRV" "$CLI" "$BENCH"; do
    [ -x "$b" ] || { echo "missing $b (run make first)" >&2; exit 1; }
done

cleanup() {
    "$CLI" -p "$PORT" shutdown nosave >/dev/null 2>&1 || true
    "$CLI" -p "$((PORT + 1))" shutdown nosave >/dev/null 2>&1 || true
    rm -rf "$WORK"
}
trap cleanup EXIT

start() { # port name extra-args...
    local port=$1 name=$2
    shift 2
    mkdir -p "$WORK/$name"
    "$SRV" --port "$port" --dir "$WORK/$name" --save '' --appendonly no --daemonize yes \
        --logfile "$WORK/$name/log" "$@"
    for _ in $(seq 50); do "$CLI" -p "$port" ping >/dev/null 2>&1 && return 0; sleep 0.1; done
    echo "server $name did not start" >&2
    exit 1
}

start "$PORT" memory
start "$((PORT + 1))" hybrid --cmo-hybrid-enabled yes --cmo-hybrid-file hybrid.dat \
    --cmo-hybrid-min-value 4096 --cmo-hybrid-cold-seconds 1

echo "mode,test,requests_per_sec,avg_ms,p50_ms,p95_ms,p99_ms,max_ms,used_memory,hybrid_spilled_keys" > "$OUT"

run() { # mode port
    local mode=$1 port=$2
    # Load: strings above the spill threshold, plus collections that go cold.
    "$BENCH" -p "$port" -q -n "$KEYS" -c "$CLIENTS" -r "$KEYS" -d "$VALUE" -t set >/dev/null
    for i in $(seq 0 199); do
        "$CLI" -p "$port" hset "h:$i" $(for f in $(seq 1 64); do printf 'f%d v%064d ' "$f" "$f"; done) >/dev/null
    done
    sleep 3 # let collections pass cmo-hybrid-cold-seconds
    local spilled mem
    for t in get set; do
        "$BENCH" -p "$port" -n "$REQ" -c "$CLIENTS" -r "$KEYS" -d "$VALUE" -t "$t" --csv 2>/dev/null |
            tail -n +2 | tr -d '"' | while IFS=, read -r test rps avg min p50 p95 p99 max; do
            spilled=$("$CLI" -p "$port" info cmo_hybrid | awk -F: '/cmo_hybrid_spilled_keys/{print $2}' | tr -d '\r')
            mem=$("$CLI" -p "$port" info memory | awk -F: '/^used_memory:/{print $2}' | tr -d '\r')
            echo "$mode,$test,$rps,$avg,$p50,$p95,$p99,$max,$mem,${spilled:-0}" >> "$OUT"
        done
    done
    "$BENCH" -p "$port" -n "$((REQ / 10))" -c "$CLIENTS" -r 200 --csv HGETALL "h:__rand_int__" 2>/dev/null |
        tail -n +2 | tr -d '"' | while IFS=, read -r test rps avg min p50 p95 p99 max; do
        mem=$("$CLI" -p "$port" info memory | awk -F: '/^used_memory:/{print $2}' | tr -d '\r')
        spilled=$("$CLI" -p "$port" info cmo_hybrid | awk -F: '/cmo_hybrid_spilled_keys/{print $2}' | tr -d '\r')
        echo "$mode,HGETALL (cold hashes),$rps,$avg,$p50,$p95,$p99,$max,$mem,${spilled:-0}" >> "$OUT"
    done
}

run memory "$PORT"
run hybrid "$((PORT + 1))"
echo "# host: $(uname -srm), cores: $(nproc), requests=$REQ clients=$CLIENTS keys=$KEYS value=$VALUE" >> "$OUT"
cat "$OUT"
echo "written: $OUT"
