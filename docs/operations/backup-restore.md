# Backup, restore and upgrades

This guide covers backing up a CallHarbor data directory, restoring it, upgrading the image and rolling back. The master key is not part of a backup. Keep an access-controlled key copy off-host and separate from off-host backups; both are required for recovery. See [secrets.md](secrets.md).

The examples use the root Compose topology from [docker.md](docker.md): service `callharbor`, data volume `callharbor-data`, an image reference from `.env` (a pinned published digest, or a locally built source tag), a host key path readable by UID 65532, and a host backup directory mounted at `/backups`. Restrict both key and backup paths, preserve the key unchanged, and move/copy backups off-host. Commands use values in `.env` and require that install setup first.

## What a backup contains

A backup is a directory named `callharbor-backup-<UTC timestamp>`, for example `callharbor-backup-20261201T093000Z`. It holds:

- `callharbor.db`: a consistent snapshot taken with SQLite `VACUUM INTO`. The live server can keep running while it is taken.
- The recording files for every recording row that is not `deleted`, including any `.damaged` copy.
- `manifest.json`: the format name and version, the schema version, the app version, the creation time, and a SHA-256 and size for every file. It also has the secret and recording counts and, when a master key is configured, a key check value. A backup of data that holds secrets or recordings always has a key check, because `backup` refuses to run without the key.

The backup does **not** contain the master key. Store it in an access-controlled off-host location separate from the backup; never keep the only key copy on the same host. A backup that holds secrets or recordings cannot be restored without the key that encrypted them.

The key check is an HKDF-SHA256 fingerprint of the key. It lets restore refuse a wrong key before it writes anything. It reveals nothing useful about the key.

The output directory must be outside the data directory. A backup refuses to write inside it.

Backups are written in a staging directory, `.callharbor-backup-<timestamp>.partial`. The manifest is written last, and the directory is renamed into place only after every file is in place. A failed backup leaves no new entry.

## Creating a backup

The CLI has three data subcommands, `backup`, `restore` and `rotate-key` (see [secrets.md](secrets.md#rotation)). `backup` and `restore` each print a one-line JSON summary on success. Exit codes are `0` for success, `1` for a failure and `2` for a usage error.

### Online, from the running container

The Compose service mounts the host directory named by `CALLHARBOR_BACKUP_PATH` at `/backups` for one-off backup commands. It must be outside the data volume and writable by UID 65532; the install guide creates it.

Start the service with `docker compose up -d` as described in [docker.md](docker.md), then take a backup:

```sh
docker compose exec callharbor /usr/local/bin/callharbor backup --out /backups
```

The database snapshot is consistent while the server keeps taking writes. Recording files that are still in progress are copied, and startup recovery settles them on the next start. The key is required: without `CALLHARBOR_MASTER_KEY_FILE` (or `CALLHARBOR_MASTER_KEY`) in the container, the backup is refused when the data holds any secret or recording. For a backup with no writes in progress, use the offline form.

### Offline, with the server stopped

```sh
docker compose stop callharbor
docker compose run --rm --no-deps callharbor backup --out /backups
docker compose start callharbor
```

`backup` and `restore` read the same environment as the server, through the same configuration loader. Compose uses the root `.env` only to fill `${...}` values in `compose.yaml`. It does not pass `.env` into the container. The application's environment comes from the service's `environment:` block and from the runtime env file named by `CALLHARBOR_OPTIONAL_ENV_FILE` (`env_file` in `compose.yaml`). `docker compose exec` runs inside the already-running container, so it uses that environment. `docker compose run` starts a new container from the same service definition, so it gets the same `env_file`. Put `CALLHARBOR_BACKUP_RETENTION_DAYS` and other application settings in the runtime env file. A value set only in `.env` does not reach the application, and pruning then uses the default of 30 days. To set the retention for one run, add `--retention-days N` (1 to 3650) to the `backup` command. The flag overrides `CALLHARBOR_BACKUP_RETENTION_DAYS` for that run only.

The master key is required whenever the data holds a secret or a recording. Without it, `backup` refuses with an error that names `CALLHARBOR_MASTER_KEY_FILE`, and it publishes nothing and prunes nothing. A backup of data with no secrets and no recordings can be taken without a key. Its manifest then has no key check, and restore has no key to check.

### Pruning

Each successful backup then removes older backups:

- A finished backup is removed when its manifest is valid and its `created_at` is older than `CALLHARBOR_BACKUP_RETENTION_DAYS` (default `30`).
- A staging directory is removed when it is older than 24 hours.
- Any entry whose name does not match the backup pattern, and any symlink, is left alone.

If pruning fails, the new backup still exists. The command reports the error and exits with `1`.

## What a restore verifies

Restore copies a backup into an empty data directory. Each file is checked against the manifest while it is copied. Then the staged copy must pass every check below before anything is committed:

- The manifest parses, has the expected format and version, and lists only clean relative paths. It lists the database.
- The backup tree has no entries the manifest does not describe, and no symlinks.
- The schema version is one this binary supports.
- If the backup holds secrets or recordings, the master key is present and matches the key check.
- Each file's size and SHA-256 match the manifest.
- The staged database passes an integrity check and its schema matches the manifest.
- Every secret decrypts with the key.
- Every `complete` and `partial` recording authenticates, and the recording row count matches the manifest.

Rows in `failed` or `recording` status are copied but not authenticated during restore. `failed` files are kept as evidence and never served. Startup recovery settles `recording` rows. If restore leaves an interrupted marker or a volume with recordings but no database, follow the leftover-state rules under "Target on failure" below; preserve any such volume that has no valid `.restore-in-progress` marker.

Restore does not run migrations, does not run recovery and does not change any recording opt-in. The server does those on its first start after restore.

### Refusals

Restore refuses, before writing data, when:

- The target already has `callharbor.db` or a recordings tree.
- The manifest is missing, is not valid JSON, or has the wrong format or version.
- The backup has an unlisted entry or a symlink.
- A manifest path is absolute, has `..`, or is otherwise not clean.
- The schema version is newer than this binary supports.
- The backup needs a master key and none is set, or the key does not match.
- A file's size or digest differs from the manifest.
- The database fails its integrity or schema check.
- A secret does not decrypt, or a recording does not authenticate.

### Target on failure

Restore writes into a staging directory named `.restore-*` inside the data directory. The staging directory is removed when a check fails. The data directory is changed only at commit, which moves the recordings tree and then the database. The database moves last, so its presence marks a finished restore.

Clean errors leave the target as it was. A failed check, a failed copy or a failed rename is undone where possible, and the error names the step. A process killed in the middle is different: it can leave a `.restore-*` directory, and it can leave a recordings tree without a database. Such leftovers are handled as follows:

- A `.restore-*` directory left by a killed restore is removed by the next restore and by every retention sweep, including the one at startup. The sweep removes only real directories, never a symlink, and reports how many it removed as `staging_dirs_removed` in the last sweep summary.
- A commit interrupted between its two renames leaves a `.restore-in-progress` marker next to a recordings tree, and no database. Rerunning restore into that same directory recognizes the marker. It removes the partial recordings tree and the marker only after every backup file has been copied and verified, including recording authentication. A backup that fails any of those checks changes nothing, and the partial tree stays in place.
- Restore refuses a recordings tree with no database and no marker. Preserve that volume and restore into a separate empty volume.
- While the `.restore-in-progress` marker exists, the server refuses to start and says so. It checks the marker before it opens the database. To finish, re-run `callharbor restore --from <backup>` into the same volume, then start the server. A marker next to a database is different: it is left by a restore that finished but could not remove its marker, or by a commit interrupted after the database moved. Check the database, then remove the marker by hand.

## Restoring

Restore into a new, empty volume, then switch the container to it. Do not remove the existing data volume first: it stays intact until the new one is verified and running. Stop the server first:

```bash
(
  set -euo pipefail
  # This is a downtime recovery path; retain the production volume untouched.
  docker compose stop callharbor
  PROJECT="ch-restore-$(date -u +%Y%m%dt%H%M%Sz)"
  export CALLHARBOR_DATA_VOLUME="${PROJECT}-data"
  VOLUMES=$(docker volume ls --format '{{.Name}}')
  if grep -Fqx "$CALLHARBOR_DATA_VOLUME" <<< "$VOLUMES"; then
    echo 'Restore volume already exists; choose a fresh project name.' >&2
    exit 1
  fi
  docker volume create "$CALLHARBOR_DATA_VOLUME"
  BACKUP_DIR="/backups/callharbor-backup-REPLACE_TIMESTAMP"
  docker compose -p "$PROJECT" config --quiet
  docker compose -p "$PROJECT" run --rm --no-deps callharbor restore --from "$BACKUP_DIR"
  printf 'Restored volume: %s\n' "$CALLHARBOR_DATA_VOLUME"
)
```

Replace `REPLACE_TIMESTAMP` in `BACKUP_DIR` with the actual directory suffix, retaining the shell variable quoting. This refuses to proceed if the generated volume already exists; never substitute or select the original volume. Run the block from the directory that holds `compose.yaml` and `.env`. The block sets `CALLHARBOR_DATA_VOLUME` only for its own commands. It takes `CALLHARBOR_IMAGE` from `.env`, so set that to the image you intend to restore with before running it. Use the same master key that encrypted the backup. A different key is refused before any data is written. Keep the original data volume and key. Do not edit `.env` to change the data volume, and do not start the restored service, unless the restore command succeeds.

The restore leaves a `ch-restore-<UTC>_default` network behind. After the restored service is verified, clean it up with `docker compose -p <project> down`, where `<project>` is the printed volume name without its `-data` suffix. Do not add `-v`, because that would remove the restored volume. Never use the project name of the original volume.

Close public ingress, and omit both `CALLHARBOR_PUBLIC_URL` and `CALLHARBOR_OIDC_CONFIG_FILE` from the runtime env file before starting. Preserve its retention settings. Record the original volume and image; after a successful restore, set `CALLHARBOR_DATA_VOLUME` in `.env` to the restored volume's name so future commands don't revert to the old volume when the shell exits. Then run `docker compose up -d`, check readiness and sign in locally using an existing standalone account. Confirm that expected calls and an authorized recording are present. Do not rely on this mode to cancel queued calls: the call operator is disabled. Prefer a drained snapshot before re-enabling real providers. For a non-disruptive drill, use a separate project as shown below.

> **Warning: restored data can trigger real provider actions.** When `CALLHARBOR_PUBLIC_URL` and the master key are set, the server starts the call operator. It can dial calls queued in the snapshot and send hangups for calls that were live when it was taken. Keep the URL unset during recovery and review the restored state locally. The no-URL mode disables call workers and webhook ingress, but the Telnyx profile service remains configured; do not test/validate a telephony profile against a real provider during a restore drill. Prefer a drained snapshot before re-enabling real providers.

## Restore drill

A routine drill can run beside production without stopping or replacing its container. Use a fresh project/volume and loopback port, and a temporary runtime env copy that preserves retention and backup settings while omitting `CALLHARBOR_PUBLIC_URL` and `CALLHARBOR_OIDC_CONFIG_FILE`. It contains no provider credentials. No-URL mode disables workers/webhook ingress, but is not a general egress firewall; do not validate profiles or make provider requests. Never reuse a volume name: Compose/Docker may attach the existing volume.

1. Create a private `drill.compose.env` from the production `.env`. Set `CALLHARBOR_BACKUP_PATH` to an isolated copy of the backup directory and `CALLHARBOR_HOST_PORT` to a free port (the example uses `18080`). Point `CALLHARBOR_MASTER_KEY_PATH` at the original read-only key and `CALLHARBOR_OPTIONAL_ENV_FILE` at the private drill runtime env file described above.
2. From the repository root, use a distinct project and volume. Replace `DRILL_ENV`, `BACKUP_DIR` and the port as needed. The backup path passed to the container starts with `/backups/`, not the host directory path.

   ```bash
   (
     set -euo pipefail
     PROJECT="ch-drill-$(date -u +%Y%m%dt%H%M%Sz)"
     DRILL_ENV=/absolute/path/to/drill.compose.env
     BACKUP_DIR="/backups/callharbor-backup-REPLACE_TIMESTAMP"
     export CALLHARBOR_DATA_VOLUME="${PROJECT}-data"
     export CALLHARBOR_HOST_PORT=18080
     VOLUMES=$(docker volume ls --format '{{.Name}}')
     if grep -Fqx "$CALLHARBOR_DATA_VOLUME" <<< "$VOLUMES"; then
       echo 'Drill volume already exists; choose a fresh project name.' >&2
       exit 1
     fi
     docker compose -p "$PROJECT" --env-file "$DRILL_ENV" config --quiet
     docker compose -p "$PROJECT" --env-file "$DRILL_ENV" run --rm --no-deps callharbor restore --from "$BACKUP_DIR"
     docker compose -p "$PROJECT" --env-file "$DRILL_ENV" up -d
     printf 'Drill project: %s; volume: %s\n' "$PROJECT" "$CALLHARBOR_DATA_VOLUME"
   )
   ```
3. Once it starts, run `curl -fsS http://127.0.0.1:18080/readyz` and sign in at `http://localhost:18080` with a restored standalone account. Confirm restored calls and download/play an expected recording (use synthetic data for routine tests). The restore command itself verifies secret decryption; do not contact providers to test credentials.
4. Stop and remove only the drill project and its unique volume after review. Use the same `-p`, `--env-file`, port and volume settings for cleanup. Keep production volume/key/backups untouched.

## Upgrades

This section upgrades a published release. For a source build, see [Image selection and published releases](docker.md#image-selection-and-published-releases). Choose the target `vX.Y.Z` from [GitHub Releases](https://github.com/CallHarborMCP/callharbor/releases) and read its release notes before you start. Upgrading keeps the same data volume and master key. It keeps the runtime settings file as it is, so if `CALLHARBOR_PUBLIC_URL` is set, call workers run after the upgrade as they did before it.

Choose a release **newer** than the installed one. An older release would be an in-place downgrade, which the upgrade does not support; use the rollback for a return to an earlier version.

**Block A stages and verifies the release. It needs no downtime and changes nothing installed.** It prints the `STAGE` path, which block B needs.

```bash
(
  set -euo pipefail
  REL=vX.Y.Z   # replace with the published stable release you are upgrading to
  INSTALL="$HOME/callharbor"
  ATTEST=(--repo CallHarborMCP/callharbor --signer-workflow CallHarborMCP/callharbor/.github/workflows/release.yml --source-ref "refs/tags/$REL")
  STAGE=$(mktemp -d "$HOME/callharbor-release.XXXXXX")/$REL
  mkdir "$STAGE" && cd "$STAGE"
  for f in compose.yaml example.env INSTALL.txt SHA256SUMS; do
    curl -fsSLO "https://github.com/CallHarborMCP/callharbor/releases/download/$REL/$f"
  done
  gh attestation verify SHA256SUMS "${ATTEST[@]}" >/dev/null
  sha256sum -c SHA256SUMS
  IMAGE_REF=$(sed -n 's/^CALLHARBOR_IMAGE=//p' example.env)
  if [[ ! "$IMAGE_REF" =~ ^ghcr\.io/callharbormcp/callharbor@sha256:[0-9a-f]{64}$ ]]; then
    echo 'example.env does not pin a ghcr.io/callharbormcp/callharbor digest; stop.' >&2
    exit 1
  fi
  gh attestation verify "oci://$IMAGE_REF" "${ATTEST[@]}" >/dev/null
  docker pull "$IMAGE_REF" >/dev/null   # fetch the image before any downtime
  if [[ ! -f "$INSTALL/compose.yaml" || ! -f "$INSTALL/.env" ]]; then
    echo "No installation in $INSTALL; use the clean install instead." >&2
    exit 1
  fi
  echo '--- compose.yaml: installed (-) versus staged (+); no output means no change'
  diff -u "$INSTALL/compose.yaml" compose.yaml || true
  echo '--- keys in the staged example.env that the installed .env does not have'
  comm -13 \
    <(sed -n 's/^\([A-Z_][A-Z0-9_]*\)=.*/\1/p' "$INSTALL/.env" | sort) \
    <(sed -n 's/^\([A-Z_][A-Z0-9_]*\)=.*/\1/p' example.env | sort)
  printf 'Verified %s (%s); staged in %s\n' "$REL" "$IMAGE_REF" "$STAGE"
)
```

**Block B upgrades the installation. It causes downtime.** Before you run it, close public ingress at your reverse proxy, and let queued and live calls finish first: stopping the service ends live calls, and queued calls can be dialled when the new version starts. Keep ingress closed until the sign-in check below passes. A rollback restores the backup taken during the upgrade, so anything written after that backup is lost. Set `STAGE` to the path printed by block A, then run it from any directory. It refuses if you have exported `CALLHARBOR_*` or `COMPOSE_*` variables in the shell, because those override `.env`. This procedure does not support `COMPOSE_` settings in `.env`, and block B refuses one. It saves a rollback record outside the install directory, stops the service, takes an offline backup with the current image, and then applies the release configuration. It never copies the master key file.

```bash
(
  set -euo pipefail
  umask 077
  STAGE=/absolute/path/from/block-A/vX.Y.Z   # the STAGE path printed by block A
  INSTALL="$HOME/callharbor"

  EXPORTED=$(env | grep -E '^(CALLHARBOR|COMPOSE)_' | cut -d= -f1 || true)
  if [[ -n "$EXPORTED" ]]; then
    echo "Unset these exported variables first: $(tr '\n' ' ' <<< "$EXPORTED")" >&2
    exit 1
  fi

  # Check the staged files again, before any change.
  cd "$STAGE"
  sha256sum -c SHA256SUMS
  IMAGE_REF=$(sed -n 's/^CALLHARBOR_IMAGE=//p' example.env)
  if [[ ! "$IMAGE_REF" =~ ^ghcr\.io/callharbormcp/callharbor@sha256:[0-9a-f]{64}$ ]]; then
    echo 'Staged example.env does not pin a valid digest; stop.' >&2
    exit 1
  fi

  # Refuse before downtime: other Compose file names and COMPOSE_FILE bypass this procedure.
  cd "$INSTALL"
  for other in compose.override.yml docker-compose.override.yml docker-compose.override.yaml; do
    if [[ -e "$other" ]]; then echo "Rename $other (Compose would load it); stop." >&2; exit 1; fi
  done
  if grep -qE '^[[:space:]]*(export[[:space:]]+)?COMPOSE_' .env; then
    echo 'The installed .env sets a COMPOSE_ variable. This procedure does not support COMPOSE_ settings in .env. Not started.' >&2
    exit 1
  fi

  if grep -qE '^[[:space:]]*export[[:space:]]|^[[:space:]]+[A-Z_]|^[A-Z0-9_]+[[:space:]]+=' .env; then
    echo 'Write every setting in .env as KEY=value, without export or spaces around the name; stop.' >&2
    exit 1
  fi

  # Check the existing installation, and the release file with your override, before stopping anything.
  docker compose config --quiet
  FILES=(-f "$STAGE/compose.yaml")
  if [[ -e compose.override.yaml ]]; then FILES+=(-f compose.override.yaml); fi
  EFFECTIVE_IMAGE=$(CALLHARBOR_IMAGE="$IMAGE_REF" docker compose --project-directory "$INSTALL" --env-file .env "${FILES[@]}" config --images callharbor)
  if [[ "$EFFECTIVE_IMAGE" != "$IMAGE_REF" ]]; then
    echo 'compose.override.yaml sets its own image, so the new release would not run; remove that setting. Stop.' >&2
    exit 1
  fi
  # After a failed run, a new record would save the half-changed configuration as the "previous" one.
  if grep -qF "$IMAGE_REF" .env || [[ -z "$(docker compose ps --status running -q callharbor)" ]]; then
    echo 'The installed .env already names this release, or the service is not running. If an earlier run of block B failed, do not repeat it: follow "If block B stopped" below with the record that run printed. Not started.' >&2
    exit 1
  fi
  BACKUP_PATH=$(sed -n 's/^CALLHARBOR_BACKUP_PATH=//p' .env)
  RUNTIME_ENV=$(sed -n 's/^CALLHARBOR_OPTIONAL_ENV_FILE=//p' .env)
  if [[ -z "$BACKUP_PATH" ]] || ! sudo test -d "$BACKUP_PATH"; then
    echo 'CALLHARBOR_BACKUP_PATH in .env must be the unquoted path of an existing directory; stop.' >&2
    exit 1
  fi
  if [[ -n "$RUNTIME_ENV" && ! -f "$RUNTIME_ENV" ]]; then
    echo 'CALLHARBOR_OPTIONAL_ENV_FILE in .env must be empty or the unquoted path of an existing file; stop.' >&2
    exit 1
  fi

  # Save the rollback record: the current configuration, not the key.
  RECORD=$(mktemp -d "$HOME/callharbor-rollback-record.XXXXXX")
  echo "Rollback record: $RECORD"   # printed now, so it is known if a later step fails
  cp -p compose.yaml .env "$RECORD/"
  if [[ -e compose.override.yaml ]]; then cp -p compose.override.yaml "$RECORD/"; fi
  if [[ -n "$RUNTIME_ENV" ]]; then cp -p "$RUNTIME_ENV" "$RECORD/runtime.env"; fi

  # Offline backup with the current image, before the configuration changes.
  docker compose stop callharbor
  BACKUP_JSON=$(docker compose run --rm --no-deps callharbor backup --out /backups)
  BACKUP_NAME=$(sed -n 's/.*"backup":"\([^"]*\)".*/\1/p' <<< "$BACKUP_JSON")
  if [[ "$BACKUP_NAME" != callharbor-backup-* ]] || ! sudo test -f "$BACKUP_PATH/$BACKUP_NAME/manifest.json"; then
    echo 'Backup not found; the service is stopped on the previous configuration.' >&2
    exit 1
  fi
  printf '%s\n' "$BACKUP_NAME" > "$RECORD/backup-name"

  # Apply the release configuration. Keep the installed .env values and paths.
  cp "$STAGE/compose.yaml" compose.yaml
  sed -i "s|^CALLHARBOR_IMAGE=.*|CALLHARBOR_IMAGE=$IMAGE_REF|" .env
  [[ -z "$(tail -c1 .env)" ]] || printf '\n' >> .env   # keep appended keys on their own lines
  while IFS= read -r line; do
    key=${line%%=*}
    grep -q "^$key=" .env || printf '%s\n' "$line" >> .env
  done < <(grep -E '^[A-Z_][A-Z0-9_]*=' "$STAGE/example.env")

  docker compose config --quiet
  # Marker before any chance of starting the new version: if it exists, the snippet below must not run.
  : > "$RECORD/upgrade-started"
  docker compose up -d

  # Wait for readiness on the address Compose publishes; do not assume port 8080 on the host.
  ADDR=$(docker compose port callharbor 8080)
  for _ in $(seq 1 60); do
    curl -fsS "http://$ADDR/readyz" >/dev/null 2>&1 && break
    sleep 2
  done
  curl -fsS "http://$ADDR/readyz" >/dev/null
  printf 'Upgraded to %s; backup %s; rollback record: %s\n' "$IMAGE_REF" "$BACKUP_NAME" "$RECORD"
)
```

Then sign in locally with an existing standalone account, at `http://localhost:<port>` with the port that `docker compose port callharbor 8080` prints, and confirm your data is present. Reopen public ingress only after this check passes.

The record directory holds the pre-upgrade `compose.yaml`, `.env`, any `compose.override.yaml`, the runtime settings file, and the backup name. It does not copy the master key file. If you set the key itself as `CALLHARBOR_MASTER_KEY` in the runtime settings file, the record contains it, so protect the record like the key. Keep the record, the previous image reference, the backup and the master key until the upgrade is confirmed. Copy the backup off-host, because later backups prune backups older than `CALLHARBOR_BACKUP_RETENTION_DAYS`.

**If block B stopped with an error after it printed a rollback record, do not run it again and do not start the service by hand.** Use that record with one of the two recoveries below. Block B refuses to run while the service is stopped or `.env` already names the target release, because a second record would save the changed configuration as the previous one. If it stopped before it printed a record, nothing has changed: fix the reported problem and run it again.

**If block B stopped before it started the new version**, put back the saved configuration and start it. Block B writes the file `upgrade-started` into the record immediately before its `docker compose up -d`. If that file exists, the new version may have started, even if it has already exited, so this snippet must not run. Use the rollback below instead. The snippet refuses in that case. It also refuses without a complete record. Set `RECORD` to the directory block B printed:

```bash
(
  set -euo pipefail
  RECORD=/absolute/path/from/block-B/callharbor-rollback-record.XXXXXX   # printed by block B
  INSTALL="$HOME/callharbor"
  [[ -f "$RECORD/compose.yaml" && -f "$RECORD/.env" ]] || { echo "No saved configuration in $RECORD; stop." >&2; exit 1; }
  if [[ -e "$RECORD/upgrade-started" ]]; then
    echo "$RECORD/upgrade-started exists: the new version may have started. Do not run this snippet; use the Rollback section." >&2
    exit 1
  fi
  if [[ -e "$RECORD/recovered" ]]; then echo "$RECORD was already used for a recovery; use the record of the latest block B run. Stop." >&2; exit 1; fi
  EXPORTED=$(env | grep -E '^(CALLHARBOR|COMPOSE)_' | cut -d= -f1 || true)
  if [[ -n "$EXPORTED" ]]; then echo "Unset these exported variables first: $(tr '\n' ' ' <<< "$EXPORTED")" >&2; exit 1; fi
  cd "$INSTALL"
  cp -p "$RECORD/compose.yaml" "$RECORD/.env" .
  docker compose config --quiet
  docker compose up -d
  : > "$RECORD/recovered"   # a later upgrade makes its own record
)
```

If the marker is absent, the new version never ran on the data volume, so no data restore is needed. The backup and key are unchanged. If the snippet's own `up -d` fails, check the error and run the snippet again. After it succeeds, it marks the record as used and refuses it from then on, because a later upgrade makes its own record. After the snippet's `up -d` succeeds, run `docker compose port callharbor 8080` in the install directory, check `curl -fsS http://<address>/readyz`, and sign in locally as in the block B check. Reopen public ingress only after that.

**If block B stops after the marker was written**, including when its own `docker compose up -d` fails, treat the new version as possibly started, because it may already have migrated the database. Use the rollback below, which restores the backup into a new volume. Never start the old image on the upgraded volume.

Local edits to `compose.yaml` are replaced by the release file. Put local Compose changes in an override file, such as `compose.override.yaml` in the install directory. The upgrade keeps it. The previous `compose.yaml` is in the record. Files that an override mounts, such as the OIDC JSON file, are yours to keep; the upgrade does not copy or change them.

## Rollback

Down-migrations do not run automatically. The previous binary refuses a database with a newer schema, and it refuses a backup with a newer schema on restore. Rollback is a restore to a fresh volume, not an in-place downgrade. Do not start the previous image on the upgraded volume, even if the schema looks compatible.

Roll back only when the new version has started on the data volume and must be reverted. If the new version never started, put the saved configuration back, as described under "If block B stops", and restore no data.

Rollback loses everything written after the backup, in every table and recording: calls, transcripts, recordings, users and settings. That data stays in the upgraded volume, which you keep.

The rollback needs the master key that was in use when the backup was taken. If you rotated the key after the upgrade, a backup taken before the rotation restores only with the old key, so keep the old key until you no longer need that backup (see [Losing the master key](#losing-the-master-key) and [secrets.md](secrets.md#rotation)).

The restored instance can trigger real provider actions. Read the warning in [Restoring](#restoring) first.

**Block C restores the backup taken during the upgrade into a new volume, using the saved previous configuration.** Set `RECORD` to the record directory printed by block B. It refuses exported overrides, saves the upgraded configuration, and does not change the live data volume until the restore succeeds. Close public ingress before you run it.

```bash
(
  set -euo pipefail
  umask 077
  RECORD=/absolute/path/from/block-B/callharbor-rollback-record.XXXXXX   # printed by block B
  INSTALL="$HOME/callharbor"

  EXPORTED=$(env | grep -E '^(CALLHARBOR|COMPOSE)_' | cut -d= -f1 || true)
  if [[ -n "$EXPORTED" ]]; then
    echo "Unset these exported variables first: $(tr '\n' ' ' <<< "$EXPORTED")" >&2
    exit 1
  fi
  cd "$INSTALL"
  rm -f "$RECORD/restored-volume"   # a retry must not reuse a stale value

  # Stop the upgraded service and keep its volume. Save the upgraded configuration separately.
  docker compose stop callharbor
  UPGRADED=$(mktemp -d "$RECORD/upgraded.XXXXXX")
  cp -p compose.yaml .env "$UPGRADED/"
  for other in compose.override.yaml compose.override.yml docker-compose.override.yml docker-compose.override.yaml; do
    if [[ -e "$other" ]]; then cp -p "$other" "$UPGRADED/"; fi
  done
  RUNTIME_ENV=$(sed -n 's/^CALLHARBOR_OPTIONAL_ENV_FILE=//p' .env)
  if [[ -n "$RUNTIME_ENV" && -e "$RUNTIME_ENV" ]]; then cp -p "$RUNTIME_ENV" "$UPGRADED/runtime.env"; fi

  # Restore with the recorded configuration. Relative override paths resolve from the install directory.
  COMPOSE=(-f "$RECORD/compose.yaml" --env-file "$RECORD/.env" --project-directory "$INSTALL")
  if [[ -e "$RECORD/compose.override.yaml" ]]; then COMPOSE+=(-f "$RECORD/compose.override.yaml"); fi
  PROJECT="ch-restore-$(date -u +%Y%m%dt%H%M%Sz)"
  export CALLHARBOR_DATA_VOLUME="${PROJECT}-data"
  VOLUMES=$(docker volume ls --format '{{.Name}}')
  if grep -Fqx "$CALLHARBOR_DATA_VOLUME" <<< "$VOLUMES"; then
    echo 'Restore volume already exists; choose a fresh project name.' >&2
    exit 1
  fi
  BACKUP_DIR="/backups/$(cat "$RECORD/backup-name")"
  docker compose -p "$PROJECT" "${COMPOSE[@]}" config --quiet
  # Compose creates the volume here. It is recorded only after a successful restore.
  docker compose -p "$PROJECT" "${COMPOSE[@]}" run --rm --no-deps callharbor restore --from "$BACKUP_DIR"
  printf '%s\n' "$CALLHARBOR_DATA_VOLUME" > "$RECORD/restored-volume"
  printf 'Restored volume: %s; upgraded configuration saved in: %s\n' "$CALLHARBOR_DATA_VOLUME" "$UPGRADED"
)
```

Block C stops the upgraded service before the restore. If block C fails, the install files and the upgraded volume are unchanged, but the service stays stopped. Start the configuration that is currently in the install directory with `cd ~/callharbor && docker compose up -d`, check `/readyz`, and do not start the old image on the upgraded volume. A failed attempt can leave a `ch-restore-<UTC>_default` network and an unused `ch-restore-<UTC>-data` volume behind. Remove the network with `docker compose -p ch-restore-<UTC> down`, and that exact volume with `docker volume rm`, then run block C again. Each run restores into a new volume, and block D uses the one from the last successful run.

**Block D puts the recorded configuration back on the restored volume and starts it. It causes downtime.** It reads the volume name that block C recorded, and it refuses if block C did not succeed or the volume does not exist. Every new file is staged beside its target. The live `.env` is replaced last, in one move, so the live file never pairs the old image with the upgraded volume. A post-upgrade override is moved aside, so it cannot silently apply to the old version. The runtime settings copy drops `CALLHARBOR_PUBLIC_URL` and `CALLHARBOR_OIDC_CONFIG_FILE`, including lines with leading spaces, `export`, or spaces around `=`. The block refuses to start if the effective configuration still sets either name, for example through an override. Close public ingress before you run it.

```bash
(
  set -euo pipefail
  umask 077
  RECORD=/absolute/path/from/block-B/callharbor-rollback-record.XXXXXX   # printed by block B
  INSTALL="$HOME/callharbor"

  EXPORTED=$(env | grep -E '^(CALLHARBOR|COMPOSE)_' | cut -d= -f1 || true)
  if [[ -n "$EXPORTED" ]]; then
    echo "Unset these exported variables first: $(tr '\n' ' ' <<< "$EXPORTED")" >&2
    exit 1
  fi
  if [[ ! -f "$RECORD/restored-volume" ]]; then echo 'No restored volume recorded; block C has not succeeded. Stop.' >&2; exit 1; fi
  NEW_VOLUME=$(cat "$RECORD/restored-volume")
  if ! docker volume inspect "$NEW_VOLUME" >/dev/null 2>&1; then echo "Volume $NEW_VOLUME does not exist; stop." >&2; exit 1; fi
  if [[ ! -f "$RECORD/compose.yaml" || ! -f "$RECORD/.env" ]]; then echo "Record $RECORD is incomplete; stop." >&2; exit 1; fi
  cd "$INSTALL"

  # Stage the new .env and compose.yaml beside the live files. Nothing live changes yet.
  TMP_COMPOSE=$(mktemp "$INSTALL/.compose.yaml.XXXXXX")
  TMP_ENV=$(mktemp "$INSTALL/.env.XXXXXX")
  cp -p "$RECORD/compose.yaml" "$TMP_COMPOSE"
  cp -p "$RECORD/.env" "$TMP_ENV"
  [[ -z "$(tail -c1 "$TMP_ENV")" ]] || printf '\n' >> "$TMP_ENV"   # a missing final newline would merge lines
  if grep -q '^CALLHARBOR_DATA_VOLUME=' "$TMP_ENV"; then
    sed -i "s|^CALLHARBOR_DATA_VOLUME=.*|CALLHARBOR_DATA_VOLUME=$NEW_VOLUME|" "$TMP_ENV"
  else
    printf 'CALLHARBOR_DATA_VOLUME=%s\n' "$NEW_VOLUME" >> "$TMP_ENV"
  fi
  RUNTIME_ENV=$(sed -n 's/^CALLHARBOR_OPTIONAL_ENV_FILE=//p' "$TMP_ENV")
  if [[ -n "$RUNTIME_ENV" && ! -f "$RECORD/runtime.env" ]]; then
    rm -f "$TMP_COMPOSE" "$TMP_ENV"
    echo "The recorded .env names a runtime settings file, but $RECORD/runtime.env is missing; stop." >&2
    exit 1
  fi
  TMP_RUNTIME=""
  if [[ -n "$RUNTIME_ENV" ]]; then
    TMP_RUNTIME=$(mktemp "$(dirname "$RUNTIME_ENV")/.runtime.env.XXXXXX")
    grep -vE '^[[:space:]]*(export[[:space:]]+)?CALLHARBOR_(PUBLIC_URL|OIDC_CONFIG_FILE)[[:space:]]*=' "$RECORD/runtime.env" > "$TMP_RUNTIME" || true
    chmod --reference="$RECORD/runtime.env" "$TMP_RUNTIME"
  fi

  # Move aside any override added after the upgrade (any Compose override name).
  for other in compose.override.yaml compose.override.yml docker-compose.override.yml docker-compose.override.yaml; do
    [[ -e "$other" ]] || continue
    if [[ "$other" == compose.override.yaml && -e "$RECORD/compose.override.yaml" ]] && cmp -s "$other" "$RECORD/compose.override.yaml"; then continue; fi
    mv "$other" "$(mktemp "$RECORD/post-upgrade-override.XXXXXX")"
  done
  if [[ -e "$RECORD/compose.override.yaml" && ! -e compose.override.yaml ]]; then cp -p "$RECORD/compose.override.yaml" compose.override.yaml; fi

  # Commit: compose.yaml and the runtime settings first; the .env move is last.
  mv "$TMP_COMPOSE" compose.yaml
  if [[ -n "$TMP_RUNTIME" ]]; then mv "$TMP_RUNTIME" "$RUNTIME_ENV"; fi
  mv "$TMP_ENV" .env

  # Refuse to start if the effective configuration still sets the public URL or OIDC file.
  # The output is kept in memory and not printed.
  docker compose config --quiet
  EFFECTIVE=$(docker compose config)
  if grep -qE 'CALLHARBOR_(PUBLIC_URL|OIDC_CONFIG_FILE)' <<< "$EFFECTIVE"; then
    echo 'The effective configuration still sets CALLHARBOR_PUBLIC_URL or CALLHARBOR_OIDC_CONFIG_FILE. Not started. Do not start the service by hand or run block E. Remove the setting from compose.override.yaml or compose.yaml in the record, not from the live file, because block D copies the record over it. Keep a copy of the original file, then run block D again. After block D succeeds and before block E, put the original file back in the install directory.' >&2
    exit 1
  fi
  docker compose up -d

  # Bounded readiness wait, as in block B.
  ADDR=$(docker compose port callharbor 8080)
  for _ in $(seq 1 60); do
    curl -fsS "http://$ADDR/readyz" >/dev/null 2>&1 && break
    sleep 2
  done
  curl -fsS "http://$ADDR/readyz" >/dev/null
  CID=$(docker compose ps -q callharbor)
  docker inspect "$CID" --format 'running image: {{.Config.Image}}'
  docker inspect "$CID" --format '{{range .Mounts}}{{if eq .Destination "/data"}}data volume: {{.Name}}{{end}}{{end}}'
)
```

Then verify locally: sign in with an existing standalone account, and confirm the expected calls and one authorized recording. Use `docker compose port callharbor 8080` for the address. With no public URL set, call workers and webhook ingress stay disabled, as described in [Restoring](#restoring), so this check does not start calls. Only after this check, run Block E below, which restores the public URL and OIDC settings.

**Before Block E, read this.** Block E restores `CALLHARBOR_PUBLIC_URL` and `CALLHARBOR_OIDC_CONFIG_FILE`. With the public URL set, call workers run. Calls still queued in the restored backup can then be dialled, and hangups can be sent for calls that were live when it was taken. Review the restored state locally first, and read the warning in [Restoring](#restoring). Keep ingress closed until Block E passes and you have reviewed that state.

**Block E restores the saved runtime settings and starts the service again. It causes a second restart.** The copy is staged and moved into place, and the readiness wait is bounded. The block does not open public ingress; you do that yourself, after it passes.

```bash
(
  set -euo pipefail
  umask 077
  RECORD=/absolute/path/from/block-B/callharbor-rollback-record.XXXXXX   # printed by block B
  INSTALL="$HOME/callharbor"

  EXPORTED=$(env | grep -E '^(CALLHARBOR|COMPOSE)_' | cut -d= -f1 || true)
  if [[ -n "$EXPORTED" ]]; then
    echo "Unset these exported variables first: $(tr '\n' ' ' <<< "$EXPORTED")" >&2
    exit 1
  fi
  cd "$INSTALL"
  RUNTIME_ENV=$(sed -n 's/^CALLHARBOR_OPTIONAL_ENV_FILE=//p' .env)
  if [[ -n "$RUNTIME_ENV" && -e "$RECORD/runtime.env" ]]; then
    TMP_RUNTIME=$(mktemp "$(dirname "$RUNTIME_ENV")/.runtime.env.XXXXXX")
    cp "$RECORD/runtime.env" "$TMP_RUNTIME"
    chmod --reference="$RECORD/runtime.env" "$TMP_RUNTIME"
    mv "$TMP_RUNTIME" "$RUNTIME_ENV"
  fi

  docker compose config --quiet
  docker compose up -d

  # Bounded readiness wait, as in blocks B and D.
  ADDR=$(docker compose port callharbor 8080)
  for _ in $(seq 1 60); do
    curl -fsS "http://$ADDR/readyz" >/dev/null 2>&1 && break
    sleep 2
  done
  curl -fsS "http://$ADDR/readyz" >/dev/null
)
```

Reopen public ingress yourself after this block passes and the review above is complete.

**Source build.** Block B needs a published release, so a source build uses its own record, made in the order given in [Image selection and published releases](docker.md#image-selection-and-published-releases). Make it while the old revision is still checked out, before you check out the new one: after the checkout, the `compose.yaml` in the checkout is the new one, so a later record would not roll back. Stop the service and take the backup with the `stop` and `run ... backup` steps of the [offline form](#offline-with-the-server-stopped), but not its final `start`. Keep the service stopped until the new tag starts, so no writes fall between the backup and the upgrade. Then, in a new private directory outside the install directory (`RECORD=$(mktemp -d "$HOME/callharbor-rollback-record.XXXXXX")` with `umask 077`), copy `compose.yaml`, `.env`, `compose.override.yaml` (only if it exists) and the runtime settings file as `runtime.env`, and write the backup name to `$RECORD/backup-name`. Blocks C, D and E read these names. The start step in docker.md writes `upgrade-started` into the record before it starts the new tag; without that file, the recovery snippet above cannot tell that the new version may have run. Confirm the old tag still exists with `docker image inspect <old-tag> --format '{{.Id}}'`. The recorded `.env` names the old tag, because you copy it before you change `CALLHARBOR_IMAGE`, and D restores that line. If your checkout is not `$HOME/callharbor`, set `INSTALL` to its path at the top of the recovery snippet and of each of blocks C, D and E.

Cleanup: block C leaves a `ch-restore-<UTC>_default` network. After the restored service is verified, remove it with `docker compose -p <project> down`, where `<project>` is the printed volume name without its `-data` suffix (for example `ch-restore-20261224t164128z`). Do not add `-v`, because that would remove the restored volume. Check the restored volume still exists with `docker volume inspect <volume>`. Keep the upgraded volume until the restored instance has run for as long as you need, then remove it with `docker volume rm` only after confirming you no longer need it. Keep the previous image, the record, the backup and the master key until then.

## Expired data and backups

A backup contains data that was live when it was taken, including data that has since expired. It stays in older backups until backup pruning removes them. After a restore, the first startup sweep deletes anything that has already expired before the listener opens. See [retention.md](retention.md).

## Losing the master key

If the master key is lost, every stored secret and every recording is unrecoverable. A backup without its key cannot be decrypted. Keep the key in a separate, access-controlled location from the backups.

Master key rotation is offline and explicit: `callharbor rotate-key --new-key-file <path>`. A backup taken before a rotation restores only with the **old** key, and a backup taken after it restores only with the **new** key. Keep the old key for as long as any pre-rotation backup is kept. See the rotation sections of [secrets.md](secrets.md#rotation) and [recording-encryption.md](../security/recording-encryption.md#rotation).

`rotate-key` requires the server to be stopped, and you must not run `backup` during a rotation. `backup` refuses to start while a rotation marker exists, and it checks the marker again after staging. It also refuses a supplied key that does not match the database's key check. Backup takes no lock, so a snapshot that still mixed key versions would be possible if a rotation began mid-run. Restore's version and authentication checks refuse such a backup, so do not rely on it. A refused backup publishes nothing; a backup killed mid-run leaves only a `.callharbor-backup-*.partial` staging directory, which a later backup's prune removes once it is old enough.
