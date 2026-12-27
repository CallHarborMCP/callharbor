#!/usr/bin/env bash
# Clean-artifact smoke test of a packaged CallHarbor install, following docs/operations.
#   bash scripts/release-smoke.sh IMAGE_REF PACKAGE_DIR [--previous PREV_PACKAGE_DIR]
# PACKAGE_DIR and PREV_PACKAGE_DIR are absolute release-package.sh outputs. IMAGE_REF may be any
# reference to the candidate image (for example a version tag while the package pins a digest);
# the previous image is the CALLHARBOR_IMAGE in PREV_PACKAGE_DIR/example.env.
# Runs the PACKAGED compose.yaml and example.env in a mktemp stack with a unique
# compose project, volumes and loopback port. No provider or public URL is configured,
# so no call worker or external request starts. Every exit path tears the stack down.
#
# Without --previous: install IMAGE_REF, populate, snapshot, online backup, restore into a
# fresh volume, both logins, identical snapshot.
# With --previous: install PREV, populate, snapshot, backup (online, then offline with PREV),
# upgrade the same volume to IMAGE_REF, identical snapshot, different version, candidate backup
# restored into a scratch volume, one visible change, then roll back to PREV from the offline
# backup and check the pre-upgrade snapshot again. Follows blocks B-D of backup-restore.md.
# The version must change: --previous naming the candidate's own package fails.
set -Eeuo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

usage() { echo "Usage: bash scripts/release-smoke.sh IMAGE_REF PACKAGE_DIR [--previous PREV_PACKAGE_DIR]" >&2; exit 2; }
(( $# >= 2 )) || usage
IMAGE="$1"; PKG="$2"; shift 2
PREV_PKG=""
if (( $# > 0 )); then
  [[ "$1" == --previous && $# -eq 2 ]] || usage
  PREV_PKG="$2"
fi
# The script changes into the repository, so package paths must be absolute.
for d in "$PKG" ${PREV_PKG:+"$PREV_PKG"}; do
  [[ "$d" == /* ]] || { echo "release-smoke: package directory must be absolute: $d" >&2; exit 2; }
  [[ -f "$d/compose.yaml" && -f "$d/example.env" && -f "$d/SHA256SUMS" ]] || { echo "release-smoke: $d is not a packaged directory" >&2; exit 1; }
  # Each package must match its own SHA256SUMS, as INSTALL.txt tells users to verify.
  (cd "$d" && sha256sum -c SHA256SUMS) || { echo "release-smoke: $d fails SHA256SUMS" >&2; exit 1; }
done
# The image of a package is the single CALLHARBOR_IMAGE line in its example.env.
pkg_image() { sed -n 's/^CALLHARBOR_IMAGE=//p' "$1/example.env"; }
PREV=""
if [[ -n "$PREV_PKG" ]]; then
  PREV="$(pkg_image "$PREV_PKG")"
  [[ -n "$PREV" && "$PREV" != *$'\n'* ]] || { echo "release-smoke: $PREV_PKG/example.env needs one CALLHARBOR_IMAGE line" >&2; exit 1; }
fi
for cmd in docker curl openssl jq; do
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
USER_CREDS="$WORK/user-credentials.json"
ADMIN_JAR="$WORK/admin.jar"
USER_JAR="$WORK/user.jar"
JAR=""
READY_TIMEOUT="${SMOKE_READY_TIMEOUT:-120}"
# Pinned one-shot helper (same image as scripts/perf-compose.sh) used only to remove
# backup entries created by the container's UID 65532, which the host user cannot delete.
# Renovate maintains the pin through the custom manager in renovate.json.
HELPER="curlimages/curl:8.23.0@sha256:3fb7e13e5d179a845c97d78204f3f1064d1907037f26a3ebf91710571151fd93"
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

# login CREDS JAR: sign in and keep the session cookie and CSRF token as curl header lines in JAR.
# The cookie is Secure, so curl's cookie engine would not replay it over plain HTTP; send it explicitly.
login() {
  local creds="$1" jar="$2" hdrs="$WORK/login.headers" resp="$WORK/login.json" code cookie csrf
  code="$(curl -sS --max-time 15 -D "$hdrs" -o "$resp" -w '%{http_code}' -H 'Content-Type: application/json' --data-binary "@$creds" "$BASE/api/session")" \
    || die "POST /api/session request failed"
  [[ "$code" == 200 ]] || die "POST /api/session returned $code, expected 200"
  cookie="$(tr -d '\r' < "$hdrs" | sed -n 's/^[Ss]et-[Cc]ookie: \(callharbor_session=[^;]*\).*/\1/p' | head -1)"
  csrf="$(jq -r '.csrf_token // empty' "$resp")"
  [[ -n "$cookie" && -n "$csrf" ]] || die "login response has no session cookie or CSRF token"
  printf 'Cookie: %s\nX-CSRF-Token: %s\n' "$cookie" "$csrf" > "$jar"
  rm -f "$hdrs" "$resp"
}

# snapshot FILE: stable, explicitly projected state read with the admin session. Login-dependent
# fields (session counts, last sign-in, OIDC link) and whole bodies are left out on purpose.
snapshot() {
  local out="$1" s="$WORK/snap"
  JAR="$ADMIN_JAR"
  api GET /api/users 200 > "$s.users"
  api GET /api/secrets 200 > "$s.secrets"
  api GET /api/v1/ai-profiles 200 > "$s.ai"
  api GET /api/v1/telephony-profiles 200 > "$s.tel"
  api GET /api/preferences/recording 200 > "$s.recpref"
  api GET /api/preferences/retention 200 > "$s.retpref"
  api GET /api/v1/storage 200 > "$s.storage"
  jq -S -n \
    --slurpfile users "$s.users" --slurpfile secrets "$s.secrets" --slurpfile ai "$s.ai" \
    --slurpfile tel "$s.tel" --slurpfile recpref "$s.recpref" --slurpfile retpref "$s.retpref" \
    --slurpfile storage "$s.storage" '{
      users: ($users[0].users | map({id, username, role, active}) | sort_by(.id)),
      secrets: ($secrets[0].secrets | map({id, name, purpose}) | sort_by(.id)),
      ai_profiles: ($ai[0].profiles | map({id, name, protocol, endpoint_url, model, voice, instructions, is_default}) | sort_by(.id)),
      telephony_profiles: ($tel[0].telephony_profiles | map({id, name, provider, caller_number, connection_id}) | sort_by(.id)),
      recording_preference: {enabled: $recpref[0].enabled, acknowledged: ($recpref[0].acknowledged_at != null), retention_days: $recpref[0].retention_days},
      retention_preference: {recording_retention_days: $retpref[0].recording_retention_days, transcript_retention_days: $retpref[0].transcript_retention_days},
      recording_default_days: $storage[0].retention_policy.recording_default_days
    }' > "$out"
  rm -f "$s".*
}

# expect_populated FILE: the snapshot must hold what populate wrote, with the runtime default from the env file.
expect_populated() {
  jq -e '
    (.users | map(.username) | sort) == ["smoke-admin", "smoke-user"]
    and (.secrets | map(select(.purpose == "ai_api_key") | .name)) == ["smoke-ai-key"]
    and (.ai_profiles | map(.name)) == ["smoke-agent"]
    and (.telephony_profiles | map(.name)) == ["smoke-telephony"]
    and .recording_preference.enabled == true and .recording_preference.acknowledged == true
    and .retention_preference == {recording_retention_days: 60, transcript_retention_days: 60}
    and .recording_default_days == 45
  ' "$1" >/dev/null || { cat "$1" >&2; die "snapshot does not hold the populated state"; }
}

# same_snapshot A B: any difference fails the smoke test.
same_snapshot() {
  diff -u "$1" "$2" >&2 || die "snapshot $2 differs from $1"
}

# api METHOD PATH WANT_STATUS [BODY_FILE]: call with the session in $JAR; print the body; require the status.
api() {
  local method="$1" path="$2" want="$3" body="${4:-}" out="$WORK/api.out" got
  local args=(-sS --max-time 20 -o "$out" -w '%{http_code}' -X "$method" -H "@$JAR" -H 'Content-Type: application/json')
  if [[ -n "$body" ]]; then args+=(--data-binary "@$body"); fi
  got="$(curl "${args[@]}" "$BASE$path")" || die "$method $path request failed"
  [[ "$got" == "$want" ]] || die "$method $path returned $got, expected $want"
  cat "$out"
}

# populate: create the data that the snapshot must show before and after upgrade and restore.
populate() {
  local sid pid pw key
  JAR="$ADMIN_JAR"
  [[ -s "$JAR" ]] || die "populate needs an admin session"
  # Values are generated and written with printf (a builtin), so no secret reaches a process argument list.
  pw="$(openssl rand -hex 16)"; key="$(openssl rand -hex 16)"
  printf '{"username":"smoke-user","password":"%s"}\n' "$pw" > "$USER_CREDS"
  printf '{"username":"smoke-user","password":"%s","role":"user"}\n' "$pw" > "$WORK/user-create.json"
  api POST /api/users 201 "$WORK/user-create.json" >/dev/null
  printf '{"name":"smoke-ai-key","purpose":"ai_api_key","value":"%s"}\n' "$key" > "$WORK/secret.json"
  sid="$(api POST /api/secrets 201 "$WORK/secret.json" | jq -r .id)"
  printf '{"name":"smoke-agent","protocol":"realtime_ws","endpoint_url":"wss://realtime.example.com/v1/realtime","model":"model-x","voice":"alloy","instructions":"You are a careful assistant.","api_secret_id":"%s"}\n' "$sid" > "$WORK/ai-profile.json"
  pid="$(api POST /api/v1/ai-profiles 201 "$WORK/ai-profile.json" | jq -r .id)"
  [[ -n "$pid" && "$pid" != null ]] || die "AI profile create returned no id"
  printf '{"name":"smoke-telephony","caller_number":"+14155550100","connection_id":"conn-smoke","api_key":"%s"}\n' "$key" > "$WORK/telephony.json"
  api POST /api/v1/telephony-profiles 201 "$WORK/telephony.json" >/dev/null
  printf '{"enabled":true,"acknowledged":true}\n' > "$WORK/recording-pref.json"
  api PUT /api/preferences/recording 200 "$WORK/recording-pref.json" >/dev/null
  printf '{"recording_retention_days":60,"transcript_retention_days":60}\n' > "$WORK/retention-pref.json"
  api PUT /api/preferences/retention 200 "$WORK/retention-pref.json" >/dev/null
}

start_stack() { # start_stack IMAGE VOLUME
  setenv CALLHARBOR_IMAGE "$1"
  setenv CALLHARBOR_DATA_VOLUME "$2"
  (cd "$STACK" && dc config --quiet && dc up -d callharbor >/dev/null) || die "compose up failed"
  wait_ready
  # Every start must run the expected image reference, not one that Compose resolved differently.
  local cid got
  cid="$(cd "$STACK" && dc ps -q callharbor)"
  got="$(docker inspect --format '{{.Config.Image}}' "$cid")" || die "cannot inspect the callharbor container"
  [[ "$got" == "$1" ]] || die "container runs $got, expected $1"
}

# Backup names carry a one-second UTC timestamp and an existing name is refused, so both backup
# helpers first wait one second: consecutive backups can then never share a name.
# backup_now: online backup from the running container; prints the backup directory name from its JSON.
backup_now() {
  local out name
  sleep 1
  out="$(cd "$STACK" && dc exec -T callharbor /usr/local/bin/callharbor backup --out /backups)" || die "online backup failed"
  name="$(jq -r '.backup // empty' <<< "$out")"
  # The directory is owned by UID 65532, so the host user can stat it but not read inside it.
  [[ "$name" == callharbor-backup-* && -d "$BACKUPS/$name" ]] || die "online backup reported no backup directory: $out"
  printf '%s\n' "$name"
}

# offline_backup: with the service stopped, back up through a one-off container on the .env image.
offline_backup() {
  local out name
  sleep 1
  out="$(cd "$STACK" && dc run -T --rm --no-deps callharbor backup --out /backups)" || die "offline backup failed"
  name="$(jq -r '.backup // empty' <<< "$out")"
  [[ "$name" == callharbor-backup-* && -d "$BACKUPS/$name" ]] || die "offline backup reported no backup directory"
  printf '%s\n' "$name"
}

# diagnostics: sets DIAG_VERSION and DIAG_SCHEMA from the admin diagnostics endpoint.
diagnostics() {
  local body
  JAR="$ADMIN_JAR"
  body="$(api GET /api/v1/admin/diagnostics 200)"
  DIAG_VERSION="$(jq -r '.version // empty' <<< "$body")"
  DIAG_SCHEMA="$(jq -r '.schema_version // empty' <<< "$body")"
  [[ -n "$DIAG_VERSION" && "$DIAG_SCHEMA" =~ ^[0-9]+$ ]] || die "diagnostics lacks version or schema_version"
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
VOL_MAIN="$PROJECT-data-1"
VOL_RESTORE="$PROJECT-data-2"
VOL_ROLLBACK="$PROJECT-data-3"
VOL_SCRATCH="$PROJECT-data-4"
VOLUMES+=("$VOL_MAIN" "$VOL_RESTORE" "$VOL_ROLLBACK" "$VOL_SCRATCH")
# The first install uses the FIRST package's own compose.yaml and example.env.
FIRST_PKG="$PKG"
if [[ -n "$PREV_PKG" ]]; then FIRST_PKG="$PREV_PKG"; fi
cp "$FIRST_PKG/compose.yaml" "$STACK/compose.yaml"
cp "$FIRST_PKG/example.env" "$STACK/.env"
# A non-default runtime setting, so the storage view proves the runtime env file reaches the app.
printf 'CALLHARBOR_RECORDING_RETENTION_DEFAULT_DAYS=45\n' > "$WORK/runtime.env"
setenv CALLHARBOR_MASTER_KEY_PATH "$KEY"
setenv CALLHARBOR_BACKUP_PATH "$BACKUPS"
setenv CALLHARBOR_HOST_PORT "$PORT"
setenv CALLHARBOR_OPTIONAL_ENV_FILE "$WORK/runtime.env"
printf '{"username":"smoke-admin","password":"%s"}\n' "$(openssl rand -hex 16)" > "$CREDS"

INITIAL="$IMAGE"
if [[ -n "$PREV" ]]; then INITIAL="$PREV"; fi
# Images are not pre-pulled: Compose itself must obtain any reference that is absent locally
# (pull_policy: missing), so the smoke test exercises the packaged install's real pull path.

# upgrade_path: blocks B, C and D of docs/operations/backup-restore.md, from PREV to IMAGE.
# Runs after the first install and its online backup. Leaves the stack on VOL_ROLLBACK.
upgrade_path() {
  local record="$WORK/record" offline cand_backup
  # Block B: rollback record, stop, offline backup with the current (previous) image.
  mkdir -p "$record"
  cp "$STACK/compose.yaml" "$STACK/.env" "$WORK/runtime.env" "$record/"
  (cd "$STACK" && dc stop callharbor >/dev/null) || die "stop before upgrade failed"
  offline="$(offline_backup)"
  echo "[smoke] offline pre-upgrade backup $offline" >&2
  # Apply the candidate configuration: the packaged compose.yaml, only CALLHARBOR_IMAGE changed,
  # and keys that only the packaged example.env has appended.
  cp "$PKG/compose.yaml" "$STACK/compose.yaml"
  setenv CALLHARBOR_IMAGE "$IMAGE"
  while IFS= read -r line; do
    grep -q "^${line%%=*}=" "$STACK/.env" || printf '%s\n' "$line" >> "$STACK/.env"
  done < <(grep -E '^[A-Z_][A-Z0-9_]*=' "$PKG/example.env")
  echo "[smoke] upgrade to $IMAGE on the same volume" >&2
  start_stack "$IMAGE" "$VOL_MAIN"  # the image assertion inside start_stack runs here too
  login "$CREDS" "$ADMIN_JAR"
  login "$USER_CREDS" "$USER_JAR"
  snapshot "$WORK/upgraded.json"
  same_snapshot "$WORK/before.json" "$WORK/upgraded.json"
  diagnostics
  [[ "$DIAG_VERSION" != "$BEFORE_VERSION" ]] || die "version did not change from $BEFORE_VERSION"
  (( DIAG_SCHEMA >= BEFORE_SCHEMA )) || die "schema version went down: $BEFORE_SCHEMA -> $DIAG_SCHEMA"
  echo "[smoke] upgraded: $BEFORE_VERSION -> $DIAG_VERSION, schema $BEFORE_SCHEMA -> $DIAG_SCHEMA" >&2
  # Candidate backup, restored into a scratch volume: the product restore checks integrity, schema and secrets.
  cand_backup="$(backup_now)"
  echo "[smoke] candidate backup $cand_backup restored into a scratch volume with $IMAGE" >&2
  restore_into_fresh_volume "$IMAGE" "$cand_backup" "$VOL_SCRATCH"
  # One visible post-upgrade change, which the pre-upgrade rollback must not keep.
  start_stack "$IMAGE" "$VOL_MAIN"
  login "$CREDS" "$ADMIN_JAR"
  printf '{"recording_retention_days":61,"transcript_retention_days":60}\n' > "$WORK/retention-change.json"
  api PUT /api/preferences/retention 200 "$WORK/retention-change.json" >/dev/null
  snapshot "$WORK/changed.json"
  if diff -q "$WORK/upgraded.json" "$WORK/changed.json" >/dev/null; then die "the post-upgrade change is not visible"; fi
  # Rollback: put the recorded files back, restore the pre-upgrade offline backup with the previous image.
  (cd "$STACK" && dc stop callharbor >/dev/null) || die "stop before rollback failed"
  cp "$record/compose.yaml" "$STACK/compose.yaml"
  cp "$record/.env" "$STACK/.env"
  # Put back the recorded runtime env file (the path .env names) so the rollback uses the same settings.
  cp "$record/runtime.env" "$WORK/runtime.env"
  restore_into_fresh_volume "$PREV" "$offline" "$VOL_ROLLBACK"
  start_stack "$PREV" "$VOL_ROLLBACK"
  login "$CREDS" "$ADMIN_JAR"
  login "$USER_CREDS" "$USER_JAR"
  snapshot "$WORK/rolled-back.json"
  same_snapshot "$WORK/before.json" "$WORK/rolled-back.json"
  diagnostics
  [[ "$DIAG_VERSION" == "$BEFORE_VERSION" ]] || die "rollback version $DIAG_VERSION, expected $BEFORE_VERSION"
}

echo "[smoke] project $PROJECT: first install with $INITIAL" >&2
start_stack "$INITIAL" "$VOL_MAIN"
post_credentials /api/setup 201
login "$CREDS" "$ADMIN_JAR"
populate
snapshot "$WORK/before.json"
expect_populated "$WORK/before.json"
diagnostics
BEFORE_VERSION="$DIAG_VERSION"
BEFORE_SCHEMA="$DIAG_SCHEMA"
BACKUP="$(backup_now)"
echo "[smoke] online backup $BACKUP" >&2

if [[ -z "$PREV" ]]; then
  echo "[smoke] no --previous package: upgrade step not exercised" >&2
  restore_into_fresh_volume "$INITIAL" "$BACKUP" "$VOL_RESTORE"
  start_stack "$INITIAL" "$VOL_RESTORE"
  login "$CREDS" "$ADMIN_JAR"
  login "$USER_CREDS" "$USER_JAR"
  snapshot "$WORK/after.json"
  same_snapshot "$WORK/before.json" "$WORK/after.json"
else
  upgrade_path
fi

echo "[smoke] passed: $IMAGE from $PKG (initial $INITIAL, previous package ${PREV_PKG:-none})" >&2
