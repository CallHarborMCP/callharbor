#!/usr/bin/env bash
# Clean-artifact smoke test of a packaged CallHarbor install, following docs/operations.
#   bash scripts/release-smoke.sh IMAGE_REF PACKAGE_DIR [--previous PREV_IMAGE_REF]
# Runs the PACKAGED compose.yaml and example.env in a mktemp stack with a unique
# compose project, volumes and loopback port. No provider or public URL is configured,
# so no call worker or external request starts. Every exit path tears the stack down.
#
# Flow: first install (PREV if given, else IMAGE_REF), setup admin, login, offline-safe
# online backup, [upgrade to IMAGE_REF on the same volume, readiness + login], restore the
# pre-upgrade backup into a fresh volume with the first image, readiness + login.
# Without --previous the upgrade step is skipped and the restore still runs.
# NOTE: --previous with the same image as IMAGE_REF exercises the upgrade and rollback
# mechanics only; it is not a version-to-version upgrade test.
set -Eeuo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

usage() { echo "Usage: bash scripts/release-smoke.sh IMAGE_REF PACKAGE_DIR [--previous PREV_IMAGE_REF]" >&2; exit 2; }
(( $# >= 2 )) || usage
IMAGE="$1"; PKG="$2"; shift 2
PREV=""
if (( $# > 0 )); then
  [[ "$1" == --previous && $# -eq 2 ]] || usage
  PREV="$2"
fi
[[ -f "$PKG/compose.yaml" && -f "$PKG/example.env" ]] || { echo "release-smoke: $PKG is not a packaged directory" >&2; exit 1; }
# First content check: the package must match its own SHA256SUMS, as INSTALL.txt tells users to verify.
(cd "$PKG" && sha256sum -c SHA256SUMS) || { echo "release-smoke: $PKG fails SHA256SUMS" >&2; exit 1; }
for cmd in docker curl openssl; do
  command -v "$cmd" >/dev/null || { echo "release-smoke: missing $cmd" >&2; exit 1; }
done
docker compose version >/dev/null 2>&1 || { echo "release-smoke: Docker Compose plugin required" >&2; exit 1; }

# Compose substitutions and app settings must come only from the packaged files.
while IFS= read -r v; do unset "$v"; done < <(compgen -e | grep -E '^(CALLHARBOR|COMPOSE)_' || true)

WORK="$(mktemp -d "${TMPDIR:-/tmp}/callharbor-smoke.XXXXXX")"
PROJECT="ch-smoke-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')"
STACK="$WORK/stack"
BACKUPS="$WORK/backups"
KEY="$WORK/master.key"
CREDS="$WORK/credentials.json"
READY_TIMEOUT="${SMOKE_READY_TIMEOUT:-120}"
# Pinned one-shot helper (same digest as docs/operations/performance) used only to remove
# backup entries created by the container's UID 65532, which the host user cannot delete.
HELPER="curlimages/curl@sha256:3fb7e13e5d179a845c97d78204f3f1064d1907037f26a3ebf91710571151fd93"
VOLUMES=()
PORT=""
BASE=""

die() { echo "release-smoke: $*" >&2; exit 1; }
dc() { docker compose -p "$PROJECT" "$@"; }
setenv() { sed -i "s|^$1=.*|$1=$2|" "$STACK/.env"; }

cleanup() {
  local rc=$?
  if (( rc != 0 )) && [[ -f "$STACK/compose.yaml" ]]; then
    echo "release-smoke: failed with exit $rc; recent compose logs follow" >&2
    (cd "$STACK" && dc logs --no-color --tail 200 >&2) || true
  fi
  if [[ -f "$STACK/compose.yaml" ]]; then
    (cd "$STACK" && dc down --volumes --remove-orphans >&2) || true
  fi
  for v in "${VOLUMES[@]}"; do docker volume rm -f "$v" >/dev/null 2>&1 || true; done
  if [[ -d "$BACKUPS" ]] && ! rm -rf "$BACKUPS" 2>/dev/null; then
    docker run --rm --network none --user 0:0 --entrypoint sh -v "$BACKUPS:/b" "$HELPER" -c 'rm -rf /b/* /b/.[!.]* 2>/dev/null; true' >/dev/null 2>&1 || true
    rm -rf "$BACKUPS" || true
  fi
  rm -rf "$WORK"
  exit "$rc"
}
trap cleanup EXIT

wait_ready() {
  local deadline=$(( SECONDS + READY_TIMEOUT )) body
  while (( SECONDS < deadline )); do
    body="$(curl -fsS --max-time 3 "$BASE/readyz" 2>/dev/null || true)"
    if [[ "$body" == *'"status":"ready"'* ]]; then return 0; fi
    sleep 1
  done
  die "callharbor did not become ready on $BASE/readyz within ${READY_TIMEOUT}s"
}

# post_credentials PATH CODE: POST the credentials and require the exact HTTP status.
post_credentials() {
  local path="$1" want="$2" got
  got="$(curl -sS --max-time 15 -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' --data-binary "@$CREDS" "$BASE$path")"
  [[ "$got" == "$want" ]] || die "POST $path returned $got, expected $want"
}

start_stack() { # start_stack IMAGE VOLUME
  setenv CALLHARBOR_IMAGE "$1"
  setenv CALLHARBOR_DATA_VOLUME "$2"
  (cd "$STACK" && dc config --quiet && dc up -d callharbor >/dev/null) || die "compose up failed"
  wait_ready
}

backup_now() {
  (cd "$STACK" && dc exec -T callharbor /usr/local/bin/callharbor backup --out /backups >/dev/null) || die "online backup failed"
  shopt -s nullglob
  local found=("$BACKUPS"/callharbor-backup-*)
  shopt -u nullglob
  (( ${#found[@]} >= 1 )) || die "backup directory not created"
  basename "${found[-1]}"
}

restore_into_fresh_volume() { # restore_into_fresh_volume IMAGE BACKUP_NAME VOLUME
  local image="$1" name="$2" vol="$3"
  (cd "$STACK" && dc stop callharbor >/dev/null) || die "stop before restore failed"
  docker volume create "$vol" >/dev/null
  setenv CALLHARBOR_IMAGE "$image"
  setenv CALLHARBOR_DATA_VOLUME "$vol"
  (cd "$STACK" && dc run --rm --no-deps callharbor restore --from "/backups/$name" >/dev/null) || die "restore into $vol failed"
}

# Preflight: unset-safe ports, key readable by UID 65532, backup dir writable by it.
PORT="$(python3 -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])' 2>/dev/null)" \
  || PORT="$(( 20000 + RANDOM % 20000 ))"
BASE="http://127.0.0.1:$PORT"
mkdir -p "$STACK" "$BACKUPS"
# Test-only permissions: the container's UID 65532 must traverse WORK, read the key and write backups.
chmod 0755 "$WORK"
chmod 0777 "$BACKUPS"
umask 077
openssl rand -base64 32 > "$KEY"
chmod 0444 "$KEY"
VOLUMES+=("$PROJECT-data-1" "$PROJECT-data-2")
cp "$PKG/compose.yaml" "$STACK/compose.yaml"
cp "$PKG/example.env" "$STACK/.env"
setenv CALLHARBOR_MASTER_KEY_PATH "$KEY"
setenv CALLHARBOR_BACKUP_PATH "$BACKUPS"
setenv CALLHARBOR_HOST_PORT "$PORT"
setenv CALLHARBOR_OPTIONAL_ENV_FILE ""
printf '{"username":"smoke-admin","password":"%s"}\n' "$(openssl rand -hex 16)" > "$CREDS"

INITIAL="$IMAGE"
if [[ -n "$PREV" ]]; then INITIAL="$PREV"; fi
# Images are not pre-pulled: Compose itself must obtain any reference that is absent locally
# (pull_policy: missing), so the smoke test exercises the packaged install's real pull path.

echo "[smoke] project $PROJECT: first install with $INITIAL" >&2
start_stack "$INITIAL" "$PROJECT-data-1"
post_credentials /api/setup 201
post_credentials /api/session 200
BACKUP="$(backup_now)"
echo "[smoke] pre-upgrade backup $BACKUP" >&2

if [[ -n "$PREV" ]]; then
  echo "[smoke] upgrade to $IMAGE on the same volume" >&2
  (cd "$STACK" && dc stop callharbor >/dev/null)
  start_stack "$IMAGE" "$PROJECT-data-1"
  post_credentials /api/session 200
else
  echo "[smoke] no --previous image: upgrade step not exercised" >&2
fi

echo "[smoke] rollback: restore $BACKUP into a fresh volume with $INITIAL" >&2
restore_into_fresh_volume "$INITIAL" "$BACKUP" "$PROJECT-data-2"
start_stack "$INITIAL" "$PROJECT-data-2"
post_credentials /api/session 200

echo "[smoke] passed: $IMAGE from $PKG (initial $INITIAL)" >&2
