# Backup, restore and upgrades

This guide covers backing up a CallHarbor data directory, restoring it, upgrading the image and rolling back. The master key is not part of a backup. Keep an access-controlled key copy off-host and separate from off-host backups; both are required for recovery. See [secrets.md](secrets.md).

The examples use the root Compose topology from [docker.md](docker.md): service `callharbor`, data volume `callharbor-data`, a locally built revision-tagged image, a host key path readable by UID 65532, and a host backup directory mounted at `/backups`. Restrict both key and backup paths, preserve the key unchanged, and move/copy backups off-host. Commands use values in `.env` and require that install setup first.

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

1. Take a backup of the current version, as above.
2. Choose the new `CALLHARBOR_IMAGE` reference. For a source build, use a new tag containing the full source revision and build it with `docker build -t "$NEW_TAG" .` as in [docker.md](docker.md#image-selection-and-published-releases). For a published release, use its digest reference (`ghcr.io/callharbormcp/callharbor@sha256:<digest>`) from the release's `example.env`; see [docker.md](docker.md#published-releases). Never retag or prune the previous image; for a source build, record its image ID with `docker image inspect "$OLD_TAG" --format '{{.Id}}'`, and for a published release, keep the old digest reference.
3. After taking the backup, update `CALLHARBOR_IMAGE` in `.env` to the new tag and run `docker compose up -d` on the same data volume. Compose pulls a published image only when that exact reference is missing locally, and it never builds: a source-build tag must already exist. Migrations run at startup before the listener opens.
4. Check `GET /readyz` and sign in. Tags can be moved by an operator; do not overwrite a tag retained for rollback, and verify its image ID before using it.

## Rollback

Down-migrations do not run automatically. The previous binary refuses a database with a newer schema, and it refuses a backup with a newer schema on restore. Rollback is a restore to a fresh volume, not in-place image downgrade:

1. Stop the new service and retain its volume unchanged. Verify the saved previous image tag still has its recorded image ID; never retag/prune it.
2. In `.env`, set `CALLHARBOR_IMAGE` to the saved previous revision tag. Leave `CALLHARBOR_DATA_VOLUME` as it is for now. The restore block reads `CALLHARBOR_IMAGE` from `.env`, so the restore runs with the previous binary.
3. Restore the pre-upgrade backup with the keyed restore block in [Restoring](#restoring), unchanged. It creates its own fresh `ch-restore-<UTC>-data` volume and prints its name. Do not create the volume by hand, and do not change `CALLHARBOR_DATA_VOLUME` yet.
4. Only after step 3 succeeds, set `CALLHARBOR_DATA_VOLUME` in `.env` to the volume name the restore printed. Setting it earlier would make `docker compose up -d` attach an empty volume, which starts an uninitialized instance.
5. Close public ingress. Remove `CALLHARBOR_PUBLIC_URL` and `CALLHARBOR_OIDC_CONFIG_FILE` from the runtime env file, keep its retention settings, then run `docker compose up -d`. Check readiness and sign in locally with an existing standalone account, as in [Restoring](#restoring), before enabling public ingress or providers. Keep the prior volumes and both images until recovery is confirmed.

The AI profile grants schema (migration 0015) cannot be rolled back in place: its down migration refuses while any call uses an AI profile granted to a user other than the call's owner, so rolling back means restoring the backup taken before the upgrade.

## Expired data and backups

A backup contains data that was live when it was taken, including data that has since expired. It stays in older backups until backup pruning removes them. After a restore, the first startup sweep deletes anything that has already expired before the listener opens. See [retention.md](retention.md).

## Losing the master key

If the master key is lost, every stored secret and every recording is unrecoverable. A backup without its key cannot be decrypted. Keep the key in a separate, access-controlled location from the backups.

Master key rotation is offline and explicit: `callharbor rotate-key --new-key-file <path>`. A backup taken before a rotation restores only with the **old** key, and a backup taken after it restores only with the **new** key. Keep the old key for as long as any pre-rotation backup is kept. See the rotation sections of [secrets.md](secrets.md#rotation) and [recording-encryption.md](../security/recording-encryption.md#rotation).

`rotate-key` requires the server to be stopped, and you must not run `backup` during a rotation. `backup` refuses to start while a rotation marker exists, and it checks the marker again after staging. It also refuses a supplied key that does not match the database's key check. Backup takes no lock, so a snapshot that still mixed key versions would be possible if a rotation began mid-run. Restore's version and authentication checks refuse such a backup, so do not rely on it. A refused backup publishes nothing; a backup killed mid-run leaves only a `.callharbor-backup-*.partial` staging directory, which a later backup's prune removes once it is old enough.
