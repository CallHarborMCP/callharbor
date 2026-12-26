# Backup, restore and upgrades

This guide covers backing up the data volume, restoring it, upgrading the image and rolling back. It uses the root Compose topology from [docker.md](docker.md): the service `callharbor`, the data volume named by `CALLHARBOR_DATA_VOLUME` (default `callharbor-data`), the image named by `CALLHARBOR_IMAGE` in `.env`, the master key at `CALLHARBOR_MASTER_KEY_PATH`, and the backup directory at `CALLHARBOR_BACKUP_PATH`, mounted in the container at `/backups`.

Run the commands from the install directory. `~/callharbor` is the published-release install directory. A source build uses its checkout.

## Before you start

- **A backup holds sensitive data.** The database is not encrypted. It holds transcripts, call briefs, user accounts with password hashes, and the AI and telephony keys in encrypted form. Recordings are encrypted with the master key. Anyone who can read the backup can read the transcripts, briefs and user data. Keep the backup directory and every copy readable only by the operator account and the service.
- **The master key is not in a backup.** A backup that holds secrets or recordings cannot be restored without the key that encrypted them. Keep an access-controlled copy of the key off-host and separate from the backups. Both are needed for recovery. See [secrets.md](secrets.md) and [Back up the master key](docker.md#back-up-the-master-key).
- **Match the key to the backup.** A backup taken before a key rotation needs the old key. A backup taken after it needs the new key. See [Losing the master key](#losing-the-master-key).
- **Restores can start provider actions.** Read the warning under [Restoring](#restoring) before you run a restored service.
- **Prerequisites.** The manifest checks use `jq`, which is not part of the Docker install. Install it with `sudo apt install jq` on Debian or Ubuntu, or `sudo dnf install jq` on Fedora. Check with `jq --version`.
- **Exported settings override `.env`.** Compose reads `${...}` values from the shell first, then from the file you pass with `--env-file`. It reads `.env` only when you pass no `--env-file`. Run this before you start; the expected output is nothing:

  ```sh
  env | grep '^CALLHARBOR_' | cut -d= -f1
  ```

  If any names print, run `unset NAME` for each one in this shell before you continue.

## Creating a backup

The CLI has three data subcommands: `backup`, `restore` and `rotate-key`. `rotate-key` is described in [secrets.md](secrets.md#rotation). `backup` and `restore` print a one-line JSON summary on success. Exit codes are `0` for success, `1` for a failure and `2` for a usage error.

A backup is a directory named `callharbor-backup-<UTC timestamp>`, for example `callharbor-backup-20261201T093000Z`. It holds `callharbor.db`, a consistent snapshot taken with SQLite `VACUUM INTO`; the recording files for every recording row that is not `deleted`, including `.damaged` copies; and `manifest.json`, which lists every file with its size and SHA-256. The manifest also has the secret and recording counts, and a key check: a one-way HKDF-SHA256 fingerprint of the key. The key check lets restore refuse a wrong key before it writes anything. It does not reveal the key.

The output directory must be outside the data volume. A backup is written to a staging directory and renamed into place only after every file and the manifest are written. A failed backup leaves no new entry.

### Online, from the running container

Use this while the service runs. The snapshot is consistent; recordings still being written are copied, and startup recovery settles them on the next start.

```sh
docker compose exec callharbor /usr/local/bin/callharbor backup --out /backups
```

Expected: a one-line JSON summary with the backup name, and exit 0. The new directory appears under `CALLHARBOR_BACKUP_PATH` on the host.

The key is required when the data holds a secret or a recording. Without it, the backup is refused with an error that names `CALLHARBOR_MASTER_KEY_FILE` (or `CALLHARBOR_MASTER_KEY`). The command then publishes nothing and prunes nothing. The Compose install always sets the key file.

**A backup that succeeds does not prove that the key is right.** After a key rotation, `backup` refuses a key that does not match the database. Before the first rotation it cannot detect a wrong key: it exits 0 and writes a backup that no key can restore. Only a [restore drill](#restore-drill) proves that a backup and its key belong together. Run one after you set up backups, and after any change to the key file or its path.

### Offline, with the server stopped

Use this when no writes should happen during the backup, for example before a rotation or an upgrade.

```sh
docker compose stop callharbor
docker compose run --rm --no-deps callharbor backup --out /backups
docker compose start callharbor
```

Expected: the middle command prints the one-line JSON summary and exits 0. `docker compose ps` shows `callharbor` running after `start`.

`backup` and `restore` read the same application settings as the server: the service's `environment:` block and the runtime settings file named by `CALLHARBOR_OPTIONAL_ENV_FILE`. `.env` does not reach the container. Put `CALLHARBOR_BACKUP_RETENTION_DAYS` in that runtime file. A value only in `.env` does not reach the application, and pruning then uses the default of 30 days. To set retention for one run, add `--retention-days N` (1 to 3650) to the `backup` command.

### Pruning

After a successful backup, the command removes older backups:

- A finished backup is removed when its manifest is valid and its `created_at` is older than `CALLHARBOR_BACKUP_RETENTION_DAYS`.
- A staging directory is removed when it is older than 24 hours.
- Any entry whose name does not match the backup pattern, and any symlink, is left alone.

If pruning fails, the new backup still exists. The command reports the error and exits with `1`.

## Check and copy a backup off-host

Do this for every backup you keep. A backup that exists only on this host is lost with the host. The backup directory is owned by UID 65532, so the commands below use `sudo` to read it.

1. List the backups and note the name of the one you want:

   ```sh
   cd ~/callharbor
   sudo ls -l -- "$(sed -n 's/^CALLHARBOR_BACKUP_PATH=//p' .env)"
   ```

   Expected: one `callharbor-backup-<UTC>` directory for each backup.

2. Print the manifest summary, which reads the file only:

   ```sh
   BACKUP_NAME=callharbor-backup-REPLACE_TIMESTAMP
   BACKUP_HOST="$(sed -n 's/^CALLHARBOR_BACKUP_PATH=//p' .env)/$BACKUP_NAME"
   sudo jq -r '"format=\(.format) version=\(.format_version) schema=\(.schema_version) secrets=\(.secrets_count) recordings=\(.recordings_count) key_check=\(if .key_check then "present" else "absent" end) files=\(.files | length)"' "$BACKUP_HOST/manifest.json"
   ```

   Replace `REPLACE_TIMESTAMP` with the suffix from step 1. Expected: one line. `key_check=present` is expected when `secrets` or `recordings` is above zero. It shows that a key was set, not that it was the right key. If the command fails, the backup is incomplete. Do not copy it.

3. Copy the directory to a machine you control. Replace `backup-user@backup-host`. The remote `tar -k` refuses to overwrite any file that already exists, so a repeated copy under the same name fails instead of mixing files:

   ```sh
   sudo tar -C "$(sed -n 's/^CALLHARBOR_BACKUP_PATH=//p' .env)" -cf - "$BACKUP_NAME" | ssh backup-user@backup-host "umask 077 && tar -C \"\$HOME\" -xkf -"
   ```

   Expected: no output and exit 0. If the remote side reports `Cannot open: File exists`, a copy is already there. Check it with step 4.

4. Compare the file lists on both sides. Each side lists its files with their hashes, and the two lists must be identical. An empty list is never accepted: the block stops when either side has no files, for example when `cd` fails. `LC_ALL=C` fixes the sort order on both machines:

   ```sh
   (
     set -euo pipefail
     CHECK=$(mktemp -d "$HOME/callharbor-copy-check.XXXXXX")
     trap 'rm -rf -- "$CHECK"' EXIT
     sudo sh -c "cd \"$BACKUP_HOST\" && find . -type f -exec sha256sum {} +" | LC_ALL=C sort -k2 > "$CHECK/local.txt"
     ssh backup-user@backup-host "cd \"\$HOME/$BACKUP_NAME\" && find . -type f -exec sha256sum {} +" | LC_ALL=C sort -k2 > "$CHECK/remote.txt"
     test -s "$CHECK/local.txt" || { echo 'refusing: no local files listed' >&2; exit 1; }
     test -s "$CHECK/remote.txt" || { echo 'refusing: no remote files listed' >&2; exit 1; }
     sha256sum "$CHECK/local.txt" "$CHECK/remote.txt" | cut -c1-64
     diff "$CHECK/local.txt" "$CHECK/remote.txt"
     echo 'copy matches'
   )
   ```

   Expected: the two hash lines are identical, and `copy matches` prints. If the block stops before `copy matches`, the copy is missing, incomplete or changed. Move the bad copy aside, then repeat steps 3 and 4:

   ```sh
   ssh backup-user@backup-host "mv -n -- \"\$HOME/$BACKUP_NAME\" \"\$HOME/$BACKUP_NAME.bad\""
   ```

5. Restrict the remote copy to your account:

   ```sh
   ssh backup-user@backup-host "chmod -R go-rwx \"\$HOME/$BACKUP_NAME\""
   ```

   Expected: no output.

## Restoring

A restore writes into a new, empty volume. The original volume, its key and its image stay as they are until the restored service is verified. A restore needs the server stopped. Restores do not run migrations or recovery; the server does those on its first start.

> **Warning: restored data can trigger real provider actions.** When `CALLHARBOR_PUBLIC_URL` and the master key are set, the server can dial calls that were queued when the backup was taken, and send hangups for calls that were live then. Keep public ingress closed and the URL unset until an administrator has checked **Diagnostics** for unfinished calls of all users, as step 7 describes. Without the URL, calls and webhooks are off, but provider profiles still work: do not validate a telephony or AI profile during recovery or a drill. Prefer a backup that was taken when no calls were queued or live.

Run each block from the install directory. Replace each placeholder in capitals. Each step gives the expected result and what to do if it fails.

1. **Stop the service, save the originals and find the backup.** The record directory holds the original `.env` and runtime file, saved before any step edits them. Every later step and the abort path read from it:

   ```sh
   cd ~/callharbor
   RECORD=$(mktemp -d "$HOME/callharbor-restore-record.XXXXXX")
   chmod 0700 "$RECORD"
   cp -p .env "$RECORD/original.env"
   chmod 0600 "$RECORD/original.env"
   RUNTIME=$(sed -n 's/^CALLHARBOR_OPTIONAL_ENV_FILE=//p' .env)
   if [ -f "$RUNTIME" ]; then
     cp -p "$RUNTIME" "$RECORD/runtime-original.env"
     chmod 0600 "$RECORD/runtime-original.env"
   fi
   echo "record directory: $RECORD"
   docker compose stop callharbor
   docker compose ps
   sudo ls -l -- "$(sed -n 's/^CALLHARBOR_BACKUP_PATH=//p' .env)"
   ```

   Expected: the record directory prints; write it down. In a new shell, set it again with `RECORD=<the printed path>`. Delete the directory only after the restore is confirmed or fully aborted. `callharbor` is not running, and the listing shows the backup you want. If `stop` fails, read its output and fix it. Do not restore while the service runs.

2. **Check the image and the backup schema.** A backup from a newer release has a newer schema, and an older binary refuses it. Set the backup name from step 1 and print both:

   ```sh
   BACKUP_NAME=callharbor-backup-REPLACE_TIMESTAMP
   BACKUP_HOST="$(sed -n 's/^CALLHARBOR_BACKUP_PATH=//p' .env)/$BACKUP_NAME"
   sudo jq -r '"backup schema=\(.schema_version) app=\(.app_version)"' "$BACKUP_HOST/manifest.json"
   grep '^CALLHARBOR_IMAGE=' .env
   ```

   Expected: the backup schema and app version, then the image line from `.env`. The image must be the release that made the backup, or a newer one. If the image is older than the backup, set `CALLHARBOR_IMAGE` in `.env` to the right published reference, keeping the digest form that `.env` already uses, and run this step again. Step 1 saved the original `.env` in the record, so the abort path restores this line too.

3. **Create the restore settings file.** It is a copy of `.env` in the record directory from step 1, so `.env` is not edited for the restore itself:

   ```sh
   cd ~/callharbor
   : "${RECORD:?set RECORD to the record directory from step 1}"
   RESTORE_ENV="$RECORD/restore.env"
   cp -p .env "$RESTORE_ENV"
   chmod 0600 "$RESTORE_ENV"
   grep '^CALLHARBOR_MASTER_KEY_PATH=' "$RESTORE_ENV"
   ```

   Expected: one line naming the active key.

   If the backup was taken **before** a key rotation, it needs the old key. Set the old key's path in the restore settings file. Run `stat` first, and check that the file is the old key and not the active key:

   ```sh
   OLD_KEY=/var/lib/callharbor/REPLACE_OLD_KEY_FILE
   sudo stat -c 'owner=%u:%g mode=%a' -- "$OLD_KEY"
   sed -i "s|^CALLHARBOR_MASTER_KEY_PATH=.*|CALLHARBOR_MASTER_KEY_PATH=$OLD_KEY|" "$RESTORE_ENV"
   grep -Fxc "CALLHARBOR_MASTER_KEY_PATH=$OLD_KEY" "$RESTORE_ENV"
   ```

   Expected: `owner=65532:65532 mode=400`, then `1`. If `stat` fails, the old key is not on this host: restore it from your off-host copy first. Restore refuses a key that does not match the backup before it writes data. Step 6 switches `.env` to the same key, so the service does not start on new key material over old data.

4. **Create a new empty volume and restore into it.** The block stops if the generated name exists, and it never picks the original volume:

   ```bash
   (
     set -euo pipefail
     : "${RECORD:?set RECORD to the record directory from step 1}"
     : "${RESTORE_ENV:?set RESTORE_ENV to the restore settings file from step 3}"
     PROJECT="ch-restore-$(date -u +%Y%m%dt%H%M%Sz)"
     RESTORE_VOL="${PROJECT}-data"
     BACKUP_DIR="/backups/callharbor-backup-REPLACE_TIMESTAMP"
     VOLUMES=$(docker volume ls --format '{{.Name}}')
     if grep -Fqx "$RESTORE_VOL" <<< "$VOLUMES"; then
       echo 'Restore volume already exists; choose a fresh project name.' >&2
       exit 1
     fi
     # The exported name overrides the file, so it is the effective value.
     export CALLHARBOR_DATA_VOLUME="$RESTORE_VOL"
     docker volume create "$RESTORE_VOL" >/dev/null
     # Stop unless Compose resolves the volume to the new name.
     RESOLVED=$(docker compose -p "$PROJECT" --env-file "$RESTORE_ENV" config)
     grep -Fqx "    name: $RESTORE_VOL" <<< "$RESOLVED" \
       || { echo 'refusing: Compose does not resolve the new volume name' >&2; exit 1; }
     docker compose -p "$PROJECT" --env-file "$RESTORE_ENV" run --rm --no-deps callharbor restore --from "$BACKUP_DIR"
     printf 'Restored volume: %s\n' "$RESTORE_VOL" | tee -a "$RECORD/restored-volume"
   )
   ```

   Replace `REPLACE_TIMESTAMP` with the suffix from step 1. Expected: a one-line JSON summary, then `Restored volume: ch-restore-<UTC>-data`. The name is also appended to `$RECORD/restored-volume`. Compose warns that the volume was not created by Compose; the warning is expected here. The block never changes `.env`. Step 6 reads the name from that file.

   The summary is the same shape as the backup summary: `backup` names the backup that was restored, and `files`, `bytes` and `pruned` describe it. `pruned` is `0` for a restore, and the `backup` name does not mean a new backup was made.

   If the block fails before the summary, read the message. A refusal before any data is written leaves the new volume empty. Find its name with `docker volume ls --filter name=ch-restore-`, and remove it with `docker volume rm <name>` and its network with `docker network rm <name without -data>_default`. Then run the block again. It uses a new name each time. A key error means the key path is wrong; fix `RESTORE_ENV` and run it again.

5. **Remove the public URL and OIDC settings from the runtime file.** The restored service must start without `CALLHARBOR_PUBLIC_URL` and `CALLHARBOR_OIDC_CONFIG_FILE`. Close public ingress before this step. Step 1 saved the original file, and step 8 puts it back.

   ```sh
   (
     set -euo pipefail
     : "${RECORD:?set RECORD to the record directory from step 1}"
     cd ~/callharbor
     RUNTIME=$(sed -n 's/^CALLHARBOR_OPTIONAL_ENV_FILE=//p' "$RECORD/original.env")
     if [ ! -f "$RUNTIME" ]; then
       echo 'no runtime settings file (CALLHARBOR_OPTIONAL_ENV_FILE is unset or /dev/null); nothing to change'
       exit 0
     fi
     [ -f "$RECORD/runtime-original.env" ] || { echo 'stop: step 1 did not save the runtime file; nothing changed' >&2; exit 1; }
     sed -i -E '/^[[:space:]]*(export[[:space:]]+)?CALLHARBOR_(PUBLIC_URL|OIDC_CONFIG_FILE)[[:space:]]*=/d' "$RUNTIME"
     if grep -E '^[[:space:]]*(export[[:space:]]+)?CALLHARBOR_(PUBLIC_URL|OIDC_CONFIG_FILE)' "$RUNTIME"; then
       echo 'stop: remove the lines above from the runtime file by hand' >&2
       exit 1
     fi
     echo 'no public URL or OIDC settings in the runtime file'
   )
   ```

   Expected: either `no public URL or OIDC settings in the runtime file`, or the message about no runtime file. Compose's default for `CALLHARBOR_OPTIONAL_ENV_FILE` is `/dev/null`, so the block acts only on a regular file. Do not continue if the block prints anything else.

   If it prints `stop: step 1 did not save the runtime file`, do not repeat step 1, because that starts a new record. Check that the runtime file still holds your original settings, copy it into the record with `cp -p <the runtime file> "$RECORD/runtime-original.env"`, and run this block again.

   Retention settings stay in the runtime file, and the server deletes expired data as soon as it starts. **If you are restoring because a retention limit was set too low, put the old limits back now**, in both the runtime file and `$RECORD/runtime-original.env`. Step 8 uses the second file. Otherwise the first start deletes the restored data again. Use a backup from before the limit was lowered: recordings can keep a shorter expiry date that was already stored, and putting the limit back does not change it. Data that has passed its normal window since the backup is deleted in any case. The backup itself is not changed.

6. **Point `.env` at the restored volume and at the key that matches the backup.** The restored data is sealed with the key that `$RESTORE_ENV` names, so `.env` must name that key too. Otherwise the service starts with the wrong key. The block sets both values, adds any line that is missing, and checks the result before it exits:

   ```sh
   (
     set -euo pipefail
     : "${RECORD:?set RECORD to the record directory from step 1}"
     : "${RESTORE_ENV:?set RESTORE_ENV to the restore settings file from step 3}"
     cd ~/callharbor
     RESTORED_VOLUME=$(tail -n 1 "$RECORD/restored-volume" | sed 's/^Restored volume: //')
     KEY_PATH=$(sed -n 's/^CALLHARBOR_MASTER_KEY_PATH=//p' "$RESTORE_ENV")
     [ -n "$RESTORED_VOLUME" ] && [ -n "$KEY_PATH" ] || { echo 'refusing: no restored volume or key path recorded' >&2; exit 1; }
     set_line() { # set_line NAME VALUE FILE: replace the line, or append it
       if grep -q "^$1=" "$3"; then sed -i "s|^$1=.*|$1=$2|" "$3"; else printf '%s=%s\n' "$1" "$2" >> "$3"; fi
     }
     set_line CALLHARBOR_DATA_VOLUME "$RESTORED_VOLUME" .env
     set_line CALLHARBOR_MASTER_KEY_PATH "$KEY_PATH" .env
     grep -Fxc "CALLHARBOR_DATA_VOLUME=$RESTORED_VOLUME" .env
     grep -Fxc "CALLHARBOR_MASTER_KEY_PATH=$KEY_PATH" .env
     docker compose config --quiet
   )
   ```

   Expected: `1` for the volume line, `1` for the key line, and `config` prints nothing. Step 1 saved the original `.env`, so the abort path can restore it.

7. **Start the restored service and check it.**

   ```bash
   (
     set -euo pipefail
     cd ~/callharbor
     # Checked before the start, because a set URL lets queued calls be dialled.
     CONFIG=$(docker compose config)
     if grep -q 'CALLHARBOR_PUBLIC_URL' <<< "$CONFIG"; then
       echo 'refusing: CALLHARBOR_PUBLIC_URL is still set; see below' >&2
       exit 1
     fi
     docker compose up -d --force-recreate callharbor
     docker inspect "$(docker compose ps -q callharbor)" --format '{{range .Mounts}}{{.Source}} -> {{.Destination}}{{println}}{{end}}' | grep -E '/run/secrets/master.key|/data$'
     ADDR=$(docker compose port callharbor 8080)
     for _ in $(seq 1 60); do
       curl -fsS "http://$ADDR/readyz" >/dev/null 2>&1 && break
       sleep 1
     done
     curl -fsS "http://$ADDR/readyz"
   )
   ```

   If the block refuses because the public URL is still set, run step 5 again. If it still refuses, the setting is in `compose.override.yaml` or another Compose file. Remove it there, and put it back just before you run step 8 or the abort path.

   `--force-recreate` is required. A container that was only stopped keeps the mounts it was created with. The mount lines show the key source and the data volume the container now uses. Expected: the key mount names the key path that step 6 wrote to `.env`, the data mount names the restored volume, and `/readyz` returns `{"status":"ready"}`. The block waits up to a minute for the service. If it fails, read `docker compose logs callharbor`. The server refuses to start while a restore marker or rotation marker exists, and when the key does not match the database. Fix the cause, then run this step again.

   Sign in locally, as in [First administrator and sign-in](docker.md#first-administrator-and-sign-in), with an existing standalone administrator account. Confirm the expected calls and one authorized recording are present. With the public URL unset, calls are off, so this check starts no calls.

   Then check the unfinished calls of **all** users. The **Calls** page shows only your own calls, so do not use it for this. Open **Diagnostics** in the administration area:

   - **Outbound calls** must say `Disabled`.
   - Under **Calls by status**, every status except `Ended` and `Failed` must be `0`.

   If any other count is above zero, do not run step 8. The server can then dial the queued calls of every user, and those calls are real and can cost money. You cannot cancel them here, because hanging up a call also needs the public URL. Use the [abort path](#abort-path), or restore a backup that was taken when no calls were queued or live. If you have neither, the service can keep running as it is now, without the public URL and with calls off. There is no supported way to cancel those calls.

8. **Return to normal service, only after step 7 passes and Diagnostics shows no unfinished calls.** From this step on, queued calls in the restored data can be dialled; see the warning above. Put back both settings by restoring the saved runtime file, then restart and check:

   ```sh
   (
     set -euo pipefail
     : "${RECORD:?set RECORD to the record directory from step 1}"
     cd ~/callharbor
     RUNTIME=$(sed -n 's/^CALLHARBOR_OPTIONAL_ENV_FILE=//p' "$RECORD/original.env")
     if [ -f "$RUNTIME" ] && [ -f "$RECORD/runtime-original.env" ]; then
       cp -p "$RECORD/runtime-original.env" "$RUNTIME"
     fi
     docker compose config --quiet
     docker compose up -d --force-recreate callharbor
     ADDR=$(docker compose port callharbor 8080)
     for _ in $(seq 1 60); do
       curl -fsS "http://$ADDR/readyz" >/dev/null 2>&1 && break
       sleep 1
     done
     curl -fsS "http://$ADDR/readyz"
   )
   ```

   Expected: `/readyz` reports ready. Reopen public ingress only after this check passes.

9. **Remove the network the restore left behind.** The restore leaves a `ch-restore-<UTC>_default` network. Name it from the volume name without `-data`, print it, and check it exists. The command never uses `-v`, so the restored volume stays:

   ```sh
   (
     set -euo pipefail
     : "${RECORD:?set RECORD to the record directory from step 1}"
     VOL=$(tail -n 1 "$RECORD/restored-volume" | sed 's/^Restored volume: //')
     PROJECT_NAME="${VOL%-data}"
     case "$PROJECT_NAME" in ch-restore-*) ;; *) echo 'refusing: not a restore project' >&2; exit 1 ;; esac
     printf 'network to remove: %s_default\n' "$PROJECT_NAME"
     docker compose -p "$PROJECT_NAME" --env-file "$RECORD/restore.env" down
     docker volume inspect "$VOL" --format '{{.Name}}'
   )
   ```

   Expected: the network name prints, `down` removes the restore project's containers and network, and `inspect` prints the restored volume name. `down` has no `-v`, so the volume stays. The restore project is used here, not the original one.

10. **Keep the original volume until the restore is confirmed.** Removing the original volume is permanent. Print both names, and remove it only when they differ:

    ```sh
    (
      set -euo pipefail
      : "${RECORD:?set RECORD to the record directory from step 1}"
      ORIGINAL=$(sed -n 's/^CALLHARBOR_DATA_VOLUME=//p' "$RECORD/original.env")
      ORIGINAL=${ORIGINAL:-callharbor-data}
      ACTIVE=$(sed -n 's/^CALLHARBOR_DATA_VOLUME=//p' ~/callharbor/.env)
      echo "original: $ORIGINAL"
      echo "active:   $ACTIVE"
      [ -n "$ACTIVE" ] && [ "$ORIGINAL" != "$ACTIVE" ] || { echo 'refusing: the original volume is the active one' >&2; exit 1; }
    )
    ```

    Expected: the two names print and the check passes. Then, when you no longer need the original data, run `docker volume rm "<the original name>"` yourself. Keep the original image and the backup until then. The `$RESTORE_ENV` file holds a key path, not the key. Delete the whole record directory, with `rm -rf -- "$RECORD"`, only after the restore is confirmed or the abort path has finished.

### Abort path

Use this before the restored data has been verified, or when you want to return to the original volume and image. The restore never changed the original volume. The saved copies were made in step 1.

This also puts the public URL back. Calls that were queued in the original volume when you stopped the service are dialled as soon as it starts, even if that is hours later.

```sh
(
  set -euo pipefail
  : "${RECORD:?set RECORD to the record directory from step 1}"
  cd ~/callharbor
  docker compose stop callharbor
  cp -p "$RECORD/original.env" .env
  RUNTIME=$(sed -n 's/^CALLHARBOR_OPTIONAL_ENV_FILE=//p' .env)
  if [ -f "$RUNTIME" ] && [ -f "$RECORD/runtime-original.env" ]; then
    cp -p "$RECORD/runtime-original.env" "$RUNTIME"
  fi
  grep '^CALLHARBOR_DATA_VOLUME=' .env || echo 'CALLHARBOR_DATA_VOLUME is unset, so the default callharbor-data applies'
  docker compose config --quiet
  docker compose up -d --force-recreate callharbor
  ADDR=$(docker compose port callharbor 8080)
  for _ in $(seq 1 60); do
    curl -fsS "http://$ADDR/readyz" >/dev/null 2>&1 && break
    sleep 1
  done
  curl -fsS "http://$ADDR/readyz"
)
```

Expected: `.env` is the copy saved in step 1, `config` prints nothing, and `/readyz` reports ready. The image line is restored too, because the copy was taken before step 2 could edit it. Then remove the restored project's network as in step 9, using the restored volume name. Keep the restored volume until you decide what to do with it.

## Lost host: restoring onto a new machine

Use this when the host and its volumes are gone, and you have the backup copy, the key copy and the release. Do not run the install block in [docker.md](docker.md#clean-install-published-release) for this. Its second block creates a new master key, and a new key cannot decrypt the backup.

You need:

- **The backup**, copied off-host as in [Check and copy a backup off-host](#check-and-copy-a-backup-off-host).
- **The key**, from your off-host copy made with [Back up the master key](docker.md#back-up-the-master-key). It must be the key that was in use when the backup was taken.
- **The image reference**: the `CALLHARBOR_IMAGE` line of the release that made the backup, or a newer release. Use the digest form.
- **The compose files and `example.env`** from the same release. Step 1 downloads them and verifies the attestation.
- **The settings**: your runtime settings file from your records. Keep `CALLHARBOR_PUBLIC_URL` and `CALLHARBOR_OIDC_CONFIG_FILE` out of it until [step 8](#restoring) above.

Run these steps on the new host:

1. **Download and verify the release.** Run the download block in [docker.md, step 1](docker.md#1-download-and-verify), with the same release. Do not run its install block. Expected: `Verified vX.Y.Z`, and `~/callharbor` holds `compose.yaml` and `example.env`.
2. **Place the key at its path.** Choose the path and stream the key over SSH, so it is never printed. Replace `backup-user@backup-host` and `KEYNAME`, the name of the off-host copy:

   ```sh
   (
     set -euo pipefail
     cd ~/callharbor
     KEY=/var/lib/callharbor/master.key
     sudo install -d -o root -g root -m 0755 /var/lib/callharbor
     TMP=$(sudo mktemp /var/lib/callharbor/.master-key.XXXXXX)
     # Remove only this temporary file if anything below fails.
     trap 'sudo rm -f -- "$TMP"' ERR
     sudo bash -c 'umask 077; cat > "$1"' _ "$TMP" < <(ssh backup-user@backup-host 'cat "$HOME/KEYNAME"')
     # The key is base64 text of 32 bytes. Anything else is a failed transfer.
     [ "$(sudo base64 -d "$TMP" 2>/dev/null | wc -c)" -eq 32 ] || { echo 'refusing: the received key is not 32 bytes; the transfer failed' >&2; false; }
     sudo chown 65532:65532 "$TMP"
     sudo chmod 0400 "$TMP"
     sudo ln -T "$TMP" "$KEY"
     sudo rm -f -- "$TMP"
     trap - ERR
     sudo stat -c 'owner=%u:%g mode=%a' -- "$KEY"
   )
   ```

   Expected: `owner=65532:65532 mode=400`. On a failed transfer the block prints `refusing: the received key is not 32 bytes`, removes only the temporary file, and leaves no key at `$KEY`. The `ln` refuses if `$KEY` exists, so an existing key is never replaced.

   Check the key on this host against the off-host copy with the hash command in [Back up the master key](docker.md#back-up-the-master-key), with the paths reversed. Both hashes must match.

3. **Write `.env` and the runtime settings file.** Start from `example.env`, then set the key, backup and runtime file paths. Keep the image line as the release set it. The block stops if either file already exists. If you have no runtime settings to bring back, create an empty file and use its path for `SETTINGS`. If you had raised a retention limit, put that setting in the file first. Otherwise the default limits apply, and the first start deletes older restored data:

   ```sh
   (
     set -euo pipefail
     cd ~/callharbor
     umask 077
     KEY=/var/lib/callharbor/master.key   # the path from step 2
     SETTINGS=/path/to/your/runtime-settings-file
     RUNTIME="$HOME/.config/callharbor/runtime.env"
     [ -f "$SETTINGS" ] || { echo 'refusing: SETTINGS does not name a file' >&2; exit 1; }
     for f in .env "$RUNTIME"; do
       [ ! -e "$f" ] || { echo "refusing: $f already exists" >&2; exit 1; }
     done
     mkdir -p "$HOME/.config/callharbor"
     cp example.env .env
     sudo install -d -o 65532 -g 65532 -m 0700 /var/lib/callharbor/backups
     sed -i "s|^CALLHARBOR_MASTER_KEY_PATH=.*|CALLHARBOR_MASTER_KEY_PATH=$KEY|; s|^CALLHARBOR_BACKUP_PATH=.*|CALLHARBOR_BACKUP_PATH=/var/lib/callharbor/backups|; s|^CALLHARBOR_OPTIONAL_ENV_FILE=.*|CALLHARBOR_OPTIONAL_ENV_FILE=$RUNTIME|" .env
     cp "$SETTINGS" "$RUNTIME"
     docker compose config --quiet
   )
   ```

   Replace `/path/to/your/runtime-settings-file` with your copy. Remove `CALLHARBOR_PUBLIC_URL` and `CALLHARBOR_OIDC_CONFIG_FILE` from that copy as step 5 of [Restoring](#restoring) does. Expected: `config --quiet` prints nothing. If the block fails after it created `.env`, fix the cause, remove the `.env` and `~/.config/callharbor/runtime.env` that this attempt created, and run it again. Do not remove files that were there before.

4. **Copy the backup into the backup directory.** Stream it from the backup machine, keeping the owner the container needs:

   ```sh
   BACKUP_NAME=callharbor-backup-REPLACE_TIMESTAMP
   ssh backup-user@backup-host "tar -C \"\$HOME\" -cf - \"$BACKUP_NAME\"" | sudo tar -C /var/lib/callharbor/backups -xkf -
   sudo chown -R 65532:65532 "/var/lib/callharbor/backups/$BACKUP_NAME"
   sudo chmod -R go-rwx "/var/lib/callharbor/backups/$BACKUP_NAME"
   sudo jq -r '.format' "/var/lib/callharbor/backups/$BACKUP_NAME/manifest.json"
   ```

   Expected: `callharbor-backup`. Then continue with [Restoring](#restoring) at step 1. Three things differ on a new host. The runtime file has no public URL or OIDC settings yet, so before you run step 8, add them to `$RECORD/runtime-original.env`. Step 10 has no original volume to remove. There is no original volume to go back to, so the abort path does not apply; if the restore fails, start again at step 4 with another backup or the right key.

## Restore drill

A drill checks a backup beside production, without stopping the production container. It uses its own project, its own volume and a loopback port that is not production's. Its runtime settings omit `CALLHARBOR_PUBLIC_URL` and `CALLHARBOR_OIDC_CONFIG_FILE`, so calls and webhooks are off. This is not a general network block. A drill does not validate profiles and does not contact any provider. Do not reuse a volume name, because Compose can attach an existing volume.

Run the blocks from the install directory. Set the variables in step 1 in the same shell for steps 2 to 4.

1. **Prepare the drill files.** The drill env file is a copy of `.env` with the backup path, runtime file and port changed. The backup is copied to a private directory, so the drill never reads the production backup directory:

   ```sh
   cd ~/callharbor
   BACKUP_NAME=callharbor-backup-REPLACE_TIMESTAMP
   DRILL_DIR=$(mktemp -d "$HOME/callharbor-drill.XXXXXX")
   chmod 0700 "$DRILL_DIR"
   mkdir "$DRILL_DIR/backups-copy"
   sudo cp -a -- "$(sed -n 's/^CALLHARBOR_BACKUP_PATH=//p' .env)/$BACKUP_NAME" "$DRILL_DIR/backups-copy/"
   sudo chown -R 65532:65532 "$DRILL_DIR/backups-copy"
   sudo chmod -R u+rwX,go-rwx "$DRILL_DIR/backups-copy"
   RUNTIME=$(sed -n 's/^CALLHARBOR_OPTIONAL_ENV_FILE=//p' .env)
   DRILL_RUNTIME="$DRILL_DIR/runtime.env"
   # Compose's default is /dev/null, which is not a settings file. Copy and
   # filter only a regular file; otherwise the drill gets an empty file.
   if [ -f "$RUNTIME" ]; then
     sed -E '/^[[:space:]]*(export[[:space:]]+)?CALLHARBOR_(PUBLIC_URL|OIDC_CONFIG_FILE)[[:space:]]*=/d' "$RUNTIME" > "$DRILL_RUNTIME"
   else
     : > "$DRILL_RUNTIME"
   fi
   DRILL_ENV="$DRILL_DIR/drill.compose.env"
   DRILL_PROJECT="ch-drill-$(date -u +%Y%m%dt%H%M%Sz)"
   DRILL_VOL="${DRILL_PROJECT}-data"
   DRILL_PORT=18080
   # set_line replaces a line or appends it, so a missing line can never fall
   # back to a production value such as the default callharbor-data volume.
   set_line() { if grep -q "^$1=" "$3"; then sed -i "s|^$1=.*|$1=$2|" "$3"; else printf '%s=%s\n' "$1" "$2" >> "$3"; fi; }
   cp -p .env "$DRILL_ENV"
   set_line CALLHARBOR_BACKUP_PATH "$DRILL_DIR/backups-copy" "$DRILL_ENV"
   set_line CALLHARBOR_OPTIONAL_ENV_FILE "$DRILL_RUNTIME" "$DRILL_ENV"
   set_line CALLHARBOR_HOST_PORT "$DRILL_PORT" "$DRILL_ENV"
   set_line CALLHARBOR_DATA_VOLUME "$DRILL_VOL" "$DRILL_ENV"
   chmod 0600 "$DRILL_RUNTIME" "$DRILL_ENV"
   echo "drill directory: $DRILL_DIR"
   echo "drill project:   $DRILL_PROJECT"
   echo "drill volume:    $DRILL_VOL"
   grep -E '^(CALLHARBOR_BACKUP_PATH|CALLHARBOR_OPTIONAL_ENV_FILE|CALLHARBOR_HOST_PORT|CALLHARBOR_DATA_VOLUME)=' "$DRILL_ENV"
   grep -c -E 'CALLHARBOR_(PUBLIC_URL|OIDC_CONFIG_FILE)' "$DRILL_RUNTIME" || true
   ```

   Expected: the directory, project and volume names print. The four settings in the drill env file are the two drill paths, port `18080` and the drill volume, `ch-drill-<UTC>-data`. The last count is `0`. Port `18080` must be free. If it is not, set `DRILL_PORT` to another free port above 1024 and run `set_line CALLHARBOR_HOST_PORT "$DRILL_PORT" "$DRILL_ENV"`. The drill uses the production key, read-only. If the backup predates a key rotation, set `CALLHARBOR_MASTER_KEY_PATH` in `$DRILL_ENV` to the old key's path first, as step 3 of [Restoring](#restoring) describes. Restore refuses a key that does not match, before it writes data.

2. **Restore into a drill volume and start the drill project.** The block stops if the drill volume already exists:

   ```bash
   (
     set -euo pipefail
     : "${DRILL_ENV:?set DRILL_ENV to the drill env file from step 1}"
     : "${DRILL_PROJECT:?set DRILL_PROJECT from step 1}"
     : "${DRILL_VOL:?set DRILL_VOL from step 1}"
     BACKUP_DIR="/backups/$BACKUP_NAME"
     VOLUMES=$(docker volume ls --format '{{.Name}}')
     if grep -Fqx "$DRILL_VOL" <<< "$VOLUMES"; then
       echo 'Drill volume already exists; choose a fresh project name in step 1.' >&2
       false
     fi
     # The exported name overrides the file, so it is the effective value.
     export CALLHARBOR_DATA_VOLUME="$DRILL_VOL"
     export CALLHARBOR_HOST_PORT="${DRILL_PORT:?set DRILL_PORT from step 1}"
     RESOLVED=$(docker compose -p "$DRILL_PROJECT" --env-file "$DRILL_ENV" config)
     grep -Fqx "    name: $DRILL_VOL" <<< "$RESOLVED" \
       || { echo 'refusing: Compose does not resolve the drill volume name' >&2; false; }
     # A set URL turns calls on, and the drill would dial queued calls from the backup.
     if grep -q 'CALLHARBOR_PUBLIC_URL' <<< "$RESOLVED"; then
       echo 'refusing: CALLHARBOR_PUBLIC_URL is set in the drill configuration' >&2
       exit 1
     fi
     docker volume create "$DRILL_VOL" >/dev/null
     docker compose -p "$DRILL_PROJECT" --env-file "$DRILL_ENV" run --rm --no-deps callharbor restore --from "$BACKUP_DIR"
     docker compose -p "$DRILL_PROJECT" --env-file "$DRILL_ENV" up -d --force-recreate callharbor
     printf 'Drill project: %s; volume: %s\n' "$DRILL_PROJECT" "$DRILL_VOL"
   )
   ```

   Expected: a restore summary, then `Drill project: ch-drill-<UTC>; volume: ch-drill-<UTC>-data`. The names are kept in the shell from step 1 for the cleanup in step 4.

   If the block refuses because `CALLHARBOR_PUBLIC_URL` is set, nothing was created or started. Do not work around it: a drill with calls enabled can place real calls and hang up calls that production is handling. Remove the line from `$DRILL_RUNTIME`. If the setting is in `compose.override.yaml`, move it to your [runtime settings file](configuration.md), where step 1 filters it out of the drill copy. Then run this block again.

3. **Check the drill.** Check readiness, then sign in at `http://localhost:18080` (or your `DRILL_PORT`) with a restored standalone account:

   ```sh
   curl -fsS "http://127.0.0.1:$DRILL_PORT/readyz"
   ```

   Expected: `{"status":"ready"}`. If `curl` fails in the first seconds, wait and run it again. Confirm that the restored calls are listed and that one authorized recording plays. Use synthetic data for routine drills. The restore already decrypted every secret and recording with the key, so no provider needs to be contacted to test a credential.

4. **Clean up the drill.** Print every name first. The guards refuse production names, and `down` runs without `-v`, so no volume is removed by it. Only the named drill volume is removed, by `docker volume rm`:

   Set the four values again in a new shell, using the names printed in step 1: `DRILL_DIR`, `DRILL_ENV`, `DRILL_PROJECT` and `DRILL_VOL`. The block refuses to run if any is empty.

   ```sh
   (
     set -euo pipefail
     : "${DRILL_DIR:?set DRILL_DIR from step 1}"
     : "${DRILL_ENV:?set DRILL_ENV from step 1}"
     : "${DRILL_PROJECT:?set DRILL_PROJECT from step 1}"
     : "${DRILL_VOL:?set DRILL_VOL from step 1}"
     printf 'project:   %s\nvolume:    %s\ndirectory: %s\n' "$DRILL_PROJECT" "$DRILL_VOL" "$DRILL_DIR"
     case "$DRILL_PROJECT" in ch-drill-*) ;; *) echo 'refusing: not a drill project' >&2; exit 1 ;; esac
     case "$DRILL_VOL" in ch-drill-*-data) ;; *) echo 'refusing: not a drill volume' >&2; exit 1 ;; esac
     case "$DRILL_DIR" in "$HOME"/callharbor-drill.*) ;; *) echo 'refusing: not a drill directory' >&2; exit 1 ;; esac
     PROD_VOL=$(sed -n 's/^CALLHARBOR_DATA_VOLUME=//p' ~/callharbor/.env)
     [ -z "$PROD_VOL" ] || [ "$DRILL_VOL" != "$PROD_VOL" ] || { echo 'refusing: this is the production volume' >&2; exit 1; }
     [ "$DRILL_VOL" != callharbor-data ] || { echo 'refusing: this is the default production volume' >&2; exit 1; }
     docker compose -p "$DRILL_PROJECT" --env-file "$DRILL_ENV" down
     docker volume inspect "$DRILL_VOL" --format '{{.Name}}'
     docker volume rm "$DRILL_VOL"
     # The copy is owned by UID 65532, so it is removed with sudo, not as the operator.
     sudo rm -rf -- "$DRILL_DIR"
   )
   ```

   Expected: the names print, and the guards pass. `down` removes the drill containers and network, `inspect` shows the drill volume, `rm` removes it, and the last command deletes the private drill copy, including the files the container owned. Then confirm production is unchanged:

   ```sh
   docker compose ps
   docker inspect "$(docker compose ps -q callharbor)" --format '{{range .Mounts}}{{println .Name .Destination}}{{end}}'
   ```

   Expected: `callharbor` is still up, and the line that ends with `/data` starts with the production volume name. The production key and backups are not touched by any step of the drill.

## What if it fails

**Before any data is written.** The restore checks the target, the manifest, the backup tree and the key before it copies any file. A refusal at that point leaves the target as it was:

- The target already has `callharbor.db` or a recordings tree.
- The manifest is missing, is not valid JSON, or has the wrong format or version.
- The backup has an unlisted entry or a symlink.
- A manifest path is absolute, contains `..`, or is otherwise not clean.
- The schema version is newer than this binary supports.
- The backup needs a master key and none is set, or the key does not match. The error reads `restore: the master key does not match this backup`.

**While the copy is checked.** The restore then copies the backup into a staging directory named `.restore-*` inside the data volume and checks it there. If a check fails, it removes that directory and leaves the target as it was:

- A file's size or digest differs from the manifest.
- The database fails its integrity or schema check.
- A secret does not decrypt, or a recording does not authenticate.

**During the commit.** The data changes only at commit, which moves the recordings tree and then the database. The database moves last, so its presence marks a finished restore.

A clean error leaves the target as it was. A process killed in the middle can leave:

- A `.restore-*` directory. The next restore removes it, and so does every retention sweep, including the sweep at startup. The sweep reports the count as `staging_dirs_removed`.
- A `.restore-in-progress` marker next to a recordings tree, with no database. This is a commit interrupted between its two moves. Rerun `callharbor restore --from <backup>` into the same volume. It removes the partial recordings tree and the marker only after every file has been copied and verified. A backup that fails a check changes nothing, and the partial tree stays.
- A recordings tree with no database and no marker. Restore refuses it. Keep that volume and restore into a separate empty volume.
- A marker next to a database. This means a restore finished but could not remove its marker, or a commit stopped after the database moved. Check the database, then remove the marker by hand. The server refuses to start while the marker exists, and says so.

**After the switch.** Use the abort path in [Restoring](#restoring), which returns `.env` to the original volume and image. The restored volume is never changed by the abort, so you can compare it with the original later.

## Upgrades

This section upgrades a published release. For a source build, see [Image selection and published releases](docker.md#image-selection-and-published-releases). Choose the target `vX.Y.Z` from [GitHub Releases](https://github.com/CallHarborMCP/callharbor/releases) and read its release notes before you start. Upgrading keeps the same data volume and master key. It keeps the runtime settings file as it is, so if `CALLHARBOR_PUBLIC_URL` is set, call workers run after the upgrade as they did before it.

Choose a release **newer** than the installed one. An older release would be an in-place downgrade, which the upgrade does not support; use the rollback for a return to an earlier version.

### Upgrading from a release with ChatGPT sign-in

Releases v1.0.0 to v1.2.0 could use a ChatGPT account as an AI credential. Later releases do not. The upgrade applies this change when the new version first starts:

- **Removed:** saved ChatGPT sign-ins and unfinished sign-in attempts, the `/api/v1/chatgpt-connection` routes, and the `credential_source` and `model_source` fields of an AI profile. A request that sends either field is refused with `400 invalid_input`.
- **Kept:** each former ChatGPT profile, with its name, protocol, endpoint, model, voice, instructions, headers and default setting. It has no API key and its status is **Not checked**. API-key profiles, shares, defaults, other secrets and call history do not change.
- **Calls:** a call that would use a former ChatGPT profile is refused with `ai_profile_key_missing`, and a call that was already queued fails with the same reason. Nothing is dialed, and no other profile or key is used instead. The same refusal applies to every AI profile without an API key. Earlier releases accepted such a call and failed it later.

Before the upgrade, ask each user who connected ChatGPT to choose **Disconnect** on the **AI profiles** page. CallHarbor then deletes the saved sign-in and asks OpenAI to revoke it. If it reports that it could not confirm the revocation, the user must remove CallHarbor in their ChatGPT settings.

After the upgrade:

1. To use a former ChatGPT profile again, edit it, check the endpoint and model, enter an API key and choose **Save changes**. Then validate it. The provider may bill API-key use separately from a ChatGPT plan. To stop using it, choose another default profile.
2. If you did not disconnect before the upgrade, remove CallHarbor in your ChatGPT settings. The upgrade deletes the saved sign-in but does not ask OpenAI to revoke it.
3. Backups taken before the upgrade still hold the encrypted sign-ins. Keep them only as long as you need them for a rollback.

Using ChatGPT as an MCP client is not affected. See [Remote MCP (OAuth)](oauth-mcp.md).

### Run the upgrade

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

  if grep -qE '^[[:space:]]*export[[:space:]]|^[[:space:]]+[A-Z_]|^[A-Z0-9_]+[[:space:]]+=|^[A-Z0-9_]+[[:space:]]*:' .env; then
    echo 'Write every setting in .env as KEY=value (no export, spaces or ":" after the name); stop.' >&2
    exit 1
  fi

  # Check the existing installation, and the release file with your override, before stopping anything.
  docker compose config --quiet
  FILES=(-f "$STAGE/compose.yaml")
  if [[ -e compose.override.yaml ]]; then FILES+=(-f compose.override.yaml); fi
  EFFECTIVE_IMAGE=$(CALLHARBOR_IMAGE="$IMAGE_REF" docker compose --project-directory "$INSTALL" --env-file "$STAGE/example.env" --env-file .env "${FILES[@]}" config --images callharbor)
  if ! grep -Fqx "$IMAGE_REF" <<< "$EFFECTIVE_IMAGE"; then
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
  while IFS= read -r line; do
    key=${line%%=*}
    grep -q "^$key=" .env || sed -i "\$a $line" .env   # in place, so the mode is kept; adds a missing final newline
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
  if grep -q '^CALLHARBOR_DATA_VOLUME=' "$TMP_ENV"; then
    sed -i "s|^CALLHARBOR_DATA_VOLUME=.*|CALLHARBOR_DATA_VOLUME=$NEW_VOLUME|" "$TMP_ENV"
  else
    sed -i "\$a CALLHARBOR_DATA_VOLUME=$NEW_VOLUME" "$TMP_ENV"   # in place, so the mode is kept; adds a missing final newline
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
    cp -p "$RECORD/runtime.env" "$TMP_RUNTIME"   # keeps the recorded mode and owner
    sed -i -E '/^[[:space:]]*(export[[:space:]]+)?CALLHARBOR_(PUBLIC_URL|OIDC_CONFIG_FILE)[[:space:]]*=/d' "$TMP_RUNTIME"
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
    cp -p "$RECORD/runtime.env" "$TMP_RUNTIME"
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

`rotate-key` requires the server to be stopped, and no backup may run during a rotation. `backup` takes no lock. If a rotation starts while a backup is staging, the snapshot can mix key versions. Restore refuses such a backup, but the backup is still wasted. Never run a backup and a rotation together. `backup` refuses to start while a rotation marker exists, and it checks the marker again after staging. It also refuses a supplied key that does not match the database's key check. A refused backup publishes nothing. A backup killed mid-run leaves only a `.callharbor-backup-*.partial` staging directory, which a later backup's pruning removes once it is old enough.

## What a restore verifies

Restore copies the backup into the new volume's staging directory, and checks each file against the manifest while it copies. Then the staged copy must pass every check below before anything is committed:

- The manifest parses, has the expected format and version, and lists only clean relative paths, including the database.
- The backup tree has no entries that the manifest does not describe, and no symlinks.
- The schema version is one this binary supports.
- If the backup holds secrets or recordings, the master key is present and matches the key check.
- Each file's size and SHA-256 match the manifest.
- The staged database passes an integrity check, and its schema matches the manifest.
- Every secret decrypts with the key.
- Every `complete` and `partial` recording authenticates, and the recording row count matches the manifest.

Rows in `failed` or `recording` status are copied but not authenticated. `failed` files are kept as evidence and never served. Startup recovery settles `recording` rows.

Restore does not run migrations or recovery, and it does not change any recording choice.
