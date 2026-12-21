#!/bin/sh
# Live smoke test: run cmod with the built web app and check the pages and API
# answer the way production must (real shell, real assets, JSON API, 404s).
# Usage: cmod-web-smoke.sh [cmod-binary] [web-dist-dir]
set -eu
BIN=${1:-cmod}
DIST=${2:-/srv/web}
PORT=${SMOKE_PORT:-18080}
TMP=$(mktemp -d)
BASE="http://127.0.0.1:$PORT"
CMO_DATABASE_URL="sqlite://$TMP/smoke.db" CMO_WEB_DIR="$DIST" CMO_LISTEN="127.0.0.1:$PORT" CMO_SECURE_COOKIES=false "$BIN" serve >"$TMP/log" 2>&1 &
PID=$!
trap 'kill $PID 2>/dev/null || true; rm -rf "$TMP"' EXIT
# Wait up to about 2 minutes for cmod to answer /api/health. The old limit was about
# 10 seconds, which a loaded CI runner can exceed while cmod opens and migrates
# its SQLite database (startup took 24 s under a 0.02 CPU cap), so the smoke
# failed with "cmod did not start" and an empty log although cmod was healthy.
# Stop early if cmod exits, and always print its log and state on failure.
i=0
until curl -fsS --max-time 5 "$BASE/api/health" >/dev/null 2>&1; do
  if ! kill -0 "$PID" 2>/dev/null; then
    status=0; wait "$PID" || status=$?
    echo "cmod exited with status $status before answering /api/health"
    cat "$TMP/log"; echo "cmod did not start"; exit 1
  fi
  i=$((i + 1))
  if [ $i -gt 600 ]; then
    echo "cmod still running but /api/health did not answer after $i attempts"
    cat "$TMP/log"; echo "cmod did not start"; exit 1
  fi
  sleep 0.2
done
fail() { echo "smoke FAILED: $*"; exit 1; }
code() { curl -s -o "$TMP/body" -w '%{http_code}' "$BASE$1"; }

[ "$(code /api/health)" = 200 ] || fail "/api/health status"
[ "$(cat "$TMP/body")" = '{"status":"ok"}' ] || fail "/api/health body: $(cat "$TMP/body")"
for p in / /login /register /pricing /contact /privacy /terms /security /app /app/memory; do
  [ "$(code "$p")" = 200 ] || fail "$p status"
  grep -q 'id="root"' "$TMP/body" || fail "$p is not the app shell"
  if grep -q '/src/main' "$TMP/body"; then fail "$p serves an unbuilt shell"; fi
done
for p in /admin /admin/audit; do
  c=$(curl -s -o /dev/null -w '%{http_code} %{redirect_url}' "$BASE$p")
  case "$c" in "303 $BASE/login"*) ;; *) fail "$p must redirect anonymous visitors to /login (got: $c)" ;; esac
done
JS=$(grep -o '/assets/index-[A-Za-z0-9_-]*\.js' "$TMP/body" | head -1)
CSS=$(grep -o '/assets/index-[A-Za-z0-9_-]*\.css' "$TMP/body" | head -1)
[ -n "$JS" ] && [ -n "$CSS" ] || fail "shell does not reference built assets"
[ "$(code "$JS")" = 200 ] || fail "$JS not served"
[ "$(wc -c <"$TMP/body")" -gt 20000 ] || fail "$JS too small"
[ "$(code "$CSS")" = 200 ] || fail "$CSS not served"
for a in /favicon.ico /favicon.svg /site.webmanifest /brand/cmo-404-animated-light.svg /brand/cmo-404-animated-dark.svg; do
  [ "$(code "$a")" = 200 ] || fail "$a not served"
done
[ "$(code /404)" = 404 ] || fail "/404 should be 404"
grep -q 'id="root"' "$TMP/body" || fail "/404 should render the app's 404 page"
[ "$(code /api/does-not-exist)" = 404 ] || fail "unknown API path"
grep -q '"error"' "$TMP/body" || fail "unknown API path must be JSON"
[ "$(code /.well-known/security.txt)" = 200 ] || fail "security.txt"
[ "$(code /api/legal/terms)" = 200 ] || fail "terms API"
grep -q 'SMS messaging terms' "$TMP/body" || fail "terms lack the SMS section"
curl -sI "$BASE/" | grep -qi "content-security-policy: default-src 'self'" || fail "web CSP missing"
[ "$(code /api/session)" = 200 ] || fail "/api/session must answer 200 when signed out"
grep -q '"authenticated":false' "$TMP/body" || fail "/api/session body: $(cat "$TMP/body")"
[ "$(code /api/account)" = 401 ] || fail "/api/account must stay 401 when signed out"
if [ -n "${EXPOSURE_CHECK:-}" ]; then
  python3 "$EXPOSURE_CHECK" "$BASE" --out "$TMP/exposure.json" || { cat "$TMP/exposure.json" 2>/dev/null; fail "exposure check"; }
fi
echo "web smoke ok: pages, assets, brand files, 404s, session, API and exposure gate checked"
