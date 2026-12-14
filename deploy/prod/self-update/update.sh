#!/usr/bin/env bash
# Cache Me Outside host self-updater.
#
# Polls GitGoat Releases and moves the production stack (cmod, cmo-server,
# cmo-agent) to the newest published release, then verifies it and rolls back
# on failure.
#
#  - A release is used only when it carries SHA256SUMS and images.txt and the
#    images.txt checksum matches. Images are pulled by the digests in
#    images.txt, never by a moving tag.
#  - Before an update the cmod data directory is copied to the state volume and
#    .env is backed up. Rollback restores both, then re-verifies.
#  - Verification: every service healthy, "cmod version" equals the release
#    version, and through the public URL: / is 200, /api/health is ok and an
#    unknown path is 404.
#  - A release that failed verification is not retried every poll; delete
#    $STATE_DIR/FAILED-<tag> to retry it.
# SELF_UPDATE_ENABLED defaults to false. SELF_UPDATE_FREEZE=true or a FREEZE
# file in the self-update folder holds the current release.
set -euo pipefail

SELF_UPDATE_ENABLED=${SELF_UPDATE_ENABLED:-false}
SELF_UPDATE_FREEZE=${SELF_UPDATE_FREEZE:-false}
SELF_UPDATE_CHANNEL=${SELF_UPDATE_CHANNEL:-stable}      # stable, or prerelease to follow release candidates
POLL_INTERVAL=${POLL_INTERVAL:-300}
GITGOAT_URL=${GITGOAT_URL:-https://gitgoat.io}
GITGOAT_REPOSITORY=${GITGOAT_REPOSITORY:-Godeskadmin/Cache-Me-Outside}
GITGOAT_TOKEN=${GITGOAT_TOKEN:-}
if [[ -z $GITGOAT_TOKEN && -n ${GITGOAT_TOKEN_FILE:-} && -r $GITGOAT_TOKEN_FILE ]]; then GITGOAT_TOKEN=$(tr -d '[:space:]' < "$GITGOAT_TOKEN_FILE"); fi
GITGOAT_REGISTRY=${GITGOAT_REGISTRY:-gitgoat.io}
GITGOAT_REGISTRY_USER=${GITGOAT_REGISTRY_USER:-Godeskadmin}
PUBLIC_BASE_URL=${PUBLIC_BASE_URL:?PUBLIC_BASE_URL is required}
DEPLOY_DIR=${DEPLOY_DIR:?DEPLOY_DIR is required (the host folder holding docker-compose.yml and .env)}
COMPOSE_PROJECT_NAME=${COMPOSE_PROJECT_NAME:-cmo-prod}
COMPOSE_FILES=${COMPOSE_FILES:-docker-compose.yml}
ENV_FILE=${ENV_FILE:-$DEPLOY_DIR/.env}
STATE_DIR=${STATE_DIR:-/state}
FREEZE_FILE=${FREEZE_FILE:-$DEPLOY_DIR/self-update/FREEZE}
HEALTH_ATTEMPTS=${HEALTH_ATTEMPTS:-30}
HEALTH_WAIT_SECONDS=${HEALTH_WAIT_SECONDS:-10}
NOTIFY_WEBHOOK_URL=${NOTIFY_WEBHOOK_URL:-}
SERVICES=(cmod cmo-server cmo-agent)
WORK=$STATE_DIR/work   # temp files live on the state volume, never the system TMPDIR

log() { local l; l="$(date -u +%Y-%m-%dT%H:%M:%SZ) $*"; printf '%s\n' "$l"; mkdir -p "$STATE_DIR"; printf '%s\n' "$l" >> "$STATE_DIR/update.log"; }
truthy() { case "$(printf '%s' "${1:-}" | tr '[:upper:]' '[:lower:]')" in 1|true|yes|on) return 0 ;; *) return 1 ;; esac; }
frozen() { truthy "$SELF_UPDATE_FREEZE" || [[ -f $FREEZE_FILE ]]; }
authargs() { AUTH=(); [[ -n $GITGOAT_TOKEN ]] && AUTH=(-H "Authorization: token $GITGOAT_TOKEN"); return 0; }
api() { authargs; curl -fsS -m 30 "${AUTH[@]}" "$GITGOAT_URL/api/v1/repos/$GITGOAT_REPOSITORY$1"; }
fetch() { authargs; curl -fsSL -m 120 "${AUTH[@]}" -o "$2" "$1"; }
notify() { [[ -n $NOTIFY_WEBHOOK_URL ]] && curl -fsS -m 10 -H 'Content-Type: application/json' \
  -d "$(jq -nc --arg e "$1" --arg t "$2" '{site:"cache-me-outside",event:$e,release:$t}')" "$NOTIFY_WEBHOOK_URL" >/dev/null || true; }

compose() {
  local args=(-p "$COMPOSE_PROJECT_NAME" --project-directory "$DEPLOY_DIR" --env-file "$ENV_FILE") f
  for f in $COMPOSE_FILES; do args+=(-f "$DEPLOY_DIR/$f"); done
  docker compose "${args[@]}" "$@"
}
container() { docker ps -q --filter "label=com.docker.compose.project=$COMPOSE_PROJECT_NAME" --filter "label=com.docker.compose.service=$1" | head -n1; }
running_version() { local c; c=$(container cmod); [[ -n $c ]] && docker exec "$c" /usr/local/bin/cmod version 2>/dev/null || echo ""; }

latest_release() {  # newest non-draft release on the chosen channel
  api "/releases?limit=20" | jq -c --arg ch "$SELF_UPDATE_CHANNEL" \
    '[.[] | select(.draft | not) | select($ch == "prerelease" or (.prerelease | not))] | sort_by(.published_at) | last // empty'
}
asset_url() { jq -r --arg n "$2" '.assets[]? | select(.name == $n) | .browser_download_url' <<<"$1" | head -n1; }

load_images() {  # $1 = release JSON. Sets NEW_CMOD NEW_SERVER NEW_AGENT from a checksum-verified images.txt.
  local rel=$1 sums imgs i
  rm -rf "$WORK/rel" && mkdir -p "$WORK/rel"
  sums=$(asset_url "$rel" SHA256SUMS); imgs=$(asset_url "$rel" images.txt)
  [[ -n $sums && -n $imgs ]] || { log "release has no SHA256SUMS or images.txt - skipping"; return 1; }
  fetch "$sums" "$WORK/rel/SHA256SUMS" && fetch "$imgs" "$WORK/rel/images.txt" || { log "ERROR cannot download release assets"; return 1; }
  (cd "$WORK/rel" && grep -E '[ *]images\.txt$' SHA256SUMS | sha256sum -c --quiet -) || { log "ERROR images.txt checksum mismatch"; return 1; }
  NEW_CMOD=$(awk '$1 == "cmod" {print $3}' "$WORK/rel/images.txt")
  NEW_SERVER=$(awk '$1 == "cmo-server" {print $3}' "$WORK/rel/images.txt")
  NEW_AGENT=$(awk '$1 == "cmo-agent" {print $3}' "$WORK/rel/images.txt")
  for i in "$NEW_CMOD" "$NEW_SERVER" "$NEW_AGENT"; do
    [[ $i =~ ^$GITGOAT_REGISTRY/[a-z0-9./_-]+@sha256:[0-9a-f]{64}$ ]] || { log "ERROR images.txt has an unexpected image reference"; return 1; }
  done
}

set_env() {  # rewrite one KEY=value line of .env in place (image references only, never secrets)
  local k=$1 v=$2
  if grep -q "^$k=" "$ENV_FILE"; then sed -i "s|^$k=.*|$k=$v|" "$ENV_FILE"; else printf '%s=%s\n' "$k" "$v" >> "$ENV_FILE"; fi
}

verify() {  # $1 = expected cmod version
  local want=$1 i s ok c
  for ((i = 1; i <= HEALTH_ATTEMPTS; i++)); do
    sleep "$HEALTH_WAIT_SECONDS"; ok=1
    for s in "${SERVICES[@]}"; do
      c=$(container "$s"); [[ -n $c && $(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{end}}' "$c") == healthy ]] || ok=0
    done
    [[ $ok == 1 ]] || continue
    [[ $(running_version) == "$want" ]] || continue
    curl -fsS -m 10 -o /dev/null "$PUBLIC_BASE_URL/" || continue
    curl -fsS -m 10 "$PUBLIC_BASE_URL/api/health" | jq -e '.status == "ok"' >/dev/null || continue
    [[ $(curl -s -m 10 -o /dev/null -w '%{http_code}' "$PUBLIC_BASE_URL/cmo-update-probe-404") == 404 ]] || continue
    log "verified $want (attempt $i)"; return 0
  done
  return 1
}

backup() {  # copy cmod's /data (SQLite) and .env to the state volume
  local c; c=$(container cmod)
  rm -rf "$WORK/prev" && mkdir -p "$WORK/prev"
  cp -a "$ENV_FILE" "$WORK/prev/env"
  if [[ -n $c ]]; then docker cp "$c:/data" - > "$WORK/prev/cmod-data.tar"; fi
  log "backup written ($(stat -c %s "$WORK/prev/cmod-data.tar" 2>/dev/null || echo 0) bytes of data)"
}

restore() {
  local c
  cp -a "$WORK/prev/env" "$ENV_FILE"
  compose stop cmod >/dev/null 2>&1 || true
  c=$(docker ps -aq --filter "label=com.docker.compose.project=$COMPOSE_PROJECT_NAME" --filter "label=com.docker.compose.service=cmod" | head -n1)
  if [[ -n $c && -s $WORK/prev/cmod-data.tar ]]; then docker cp - "$c:/" < "$WORK/prev/cmod-data.tar"; fi
  compose up -d --no-build "${SERVICES[@]}"
}

poll_once() {
  truthy "$SELF_UPDATE_ENABLED" || { log "self-update disabled (SELF_UPDATE_ENABLED=false)"; return 0; }
  frozen && { log "FROZEN - not updating"; return 0; }
  local rel tag want running i
  rel=$(latest_release) || { log "ERROR cannot read releases"; return 0; }
  [[ -n $rel ]] || { log "no release on channel $SELF_UPDATE_CHANNEL"; return 0; }
  tag=$(jq -r '.tag_name' <<<"$rel"); want=${tag#v}
  [[ $want =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || { log "ERROR unexpected tag $tag"; return 0; }
  running=$(running_version)
  [[ $running == "$want" ]] && { log "up to date at $want"; return 0; }
  [[ -f $STATE_DIR/FAILED-$tag ]] && { log "release $tag failed verification earlier - skipping"; return 0; }
  load_images "$rel" || return 0
  log "updating ${running:-none} -> $want"
  if [[ -n $GITGOAT_TOKEN ]]; then printf '%s' "$GITGOAT_TOKEN" | docker login "$GITGOAT_REGISTRY" -u "$GITGOAT_REGISTRY_USER" --password-stdin >/dev/null; fi
  for i in "$NEW_CMOD" "$NEW_SERVER" "$NEW_AGENT"; do docker pull -q "$i" >/dev/null || { log "ERROR cannot pull $i"; return 0; }; done
  backup
  set_env CMOD_IMAGE "$NEW_CMOD"; set_env CMO_SERVER_IMAGE "$NEW_SERVER"; set_env CMO_AGENT_IMAGE "$NEW_AGENT"
  compose config -q || { log "ERROR compose config invalid - restoring .env"; cp -a "$WORK/prev/env" "$ENV_FILE"; return 0; }
  compose up -d --no-build --pull never "${SERVICES[@]}"
  if verify "$want"; then log "updated to $want"; notify self-update-ok "$tag"; return 0; fi
  log "ERROR verification failed for $want - rolling back"
  restore
  if [[ -n $running ]] && verify "$running"; then log "rolled back to $running"; else log "ERROR rollback verification failed"; fi
  touch "$STATE_DIR/FAILED-$tag"; notify self-update-failed "$tag"
}

case ${1:-loop} in
  once) poll_once ;;
  loop) while true; do poll_once || log "ERROR poll failed"; sleep "$POLL_INTERVAL"; done ;;
  latest) latest_release | jq -r '.tag_name // empty' ;;
  *) echo "usage: cmo-update once|loop|latest" >&2; exit 2 ;;
esac
