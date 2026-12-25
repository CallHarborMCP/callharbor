# Secrets and the master key

CallHarbor stores telephony and AI API keys, and each user's ChatGPT sign-in tokens, encrypted in the database. Each value is sealed with AES-256-GCM under one **master key** that you supply. The master key is never stored in the database, never logged and never returned by any API.

This guide covers the key file, startup behavior, backups, rotation and the rules for secret values. Install steps are in [docker.md](docker.md). Backup and restore steps are in [backup-restore.md](backup-restore.md).

## Key file

The install in [docker.md](docker.md) creates the master key at the path that `CALLHARBOR_MASTER_KEY_PATH` names in `.env`, by default `/var/lib/callharbor/master.key`. Compose mounts that file read-only at `/run/secrets/master.key`, and `compose.yaml` sets `CALLHARBOR_MASTER_KEY_FILE` to that path inside the container. Do not set `CALLHARBOR_MASTER_KEY_FILE` yourself in a Compose install.

The file holds the base64 text of 32 random bytes. It must be owned by UID 65532 with mode `0400`, as the install block sets it.

Do not generate a replacement key for an existing installation. A new key cannot decrypt rows sealed with the old one. The only supported way to change the key is [rotation](#rotation).

Outside Compose, `CALLHARBOR_MASTER_KEY` can hold the same base64 value. Environment values are more visible, through process listings and container inspection, so prefer the file. If both are set, the file is used and the variable is ignored.

### Check the key file without printing it

Run from the install directory, `~/callharbor`:

```sh
cd ~/callharbor
KEY=$(sed -n 's/^CALLHARBOR_MASTER_KEY_PATH=//p' .env)
sudo stat -c 'owner=%u:%g mode=%a' "$KEY"
sudo base64 -d "$KEY" | wc -c
```

Expected output: `owner=65532:65532 mode=400`, then `32`. The key is not printed.

If the owner or mode is wrong, run `sudo chown 65532:65532 "$KEY"` and `sudo chmod 0400 "$KEY"`, then check again. If `base64` reports invalid input, or the count is not `32`, the file is not a usable key. Do not start CallHarbor with it. Restore the key from your off-host copy.

### Off-host copy

Keep an access-controlled copy of the key on a machine you control, away from this host and away from backups. [Back up the master key](docker.md#back-up-the-master-key) has the copy command and the hash check. Record where the copy lives.

## Startup behavior

The server reads the key once at startup. It fails closed:

| Situation | Result |
| --- | --- |
| Key file exists, is readable, holds a valid key, and matches this database | Server starts. Secrets can be written and read. |
| Valid key that is wrong for a database that was never rotated | Server starts. A never-rotated database stores no key check, so startup cannot detect the wrong key. The failure appears when a secret is decrypted. Run the [restore drill](backup-restore.md#restore-drill) to prove the key. |
| Key file missing on the host | `docker compose up` fails with `bind source path does not exist`. Restore the file, or fix `CALLHARBOR_MASTER_KEY_PATH` and run `docker compose up -d --force-recreate callharbor`. An existing container keeps the old path without `--force-recreate`. |
| Key file present but unreadable inside the container | Server refuses to start with `secrets: read master key file: ...`. It does not fall back to `CALLHARBOR_MASTER_KEY`. |
| Key not valid base64, or not 32 bytes | Server refuses to start. The error never shows the key. |
| No key configured, and stored secrets exist | Server refuses to start and reports how many secrets exist. Set the key, or restore it from backup. |
| No key configured, and no stored secrets | Server starts. Writing a secret returns `503 secrets_unavailable`. |
| Valid key, but the database was rotated to another key | Server refuses to start with `the configured master key does not match this database, which was rotated to key version N; start the server with the new key`. Point `CALLHARBOR_MASTER_KEY_PATH` at the key that the rotation produced. |
| Rotation marker `.key-rotation-in-progress` exists in the data directory | Server refuses to start. Finish the rotation first. See [Interrupted rotation](#interrupted-rotation). |

The Compose install always sets the key file, so the two "no key configured" rows apply only to a run that does not set it.

The server will not run with credentials it cannot decrypt, and it never writes a secret in clear text.

## Backup

- A backup does not contain the master key.
- A backup of data that holds secrets or recordings needs the key. `backup` refuses to run without it and publishes nothing. Before the first rotation, `backup` cannot detect a wrong key, and the result cannot be restored. See [Creating a backup](backup-restore.md#creating-a-backup).
- A backup manifest stores a key check: a one-way HKDF-SHA256 fingerprint of the key. `restore` compares the key you supply with that check and refuses a mismatched key before it writes any data. The check does not replace the key. Decryption still needs the key itself.
- Keep the key and backups in separate, access-controlled places off-host. Both are required for recovery.
- **If the master key is lost, every stored secret and every recording is unrecoverable.** CallHarbor cannot decrypt them, and there is no recovery path. Users would have to re-enter their telephony and AI API keys.
- Test recovery with a [restore drill](backup-restore.md#restore-drill). Use the off-host copy of the key. Restore decrypts every secret and recording, so a drill that completes proves that the key and the backup belong together.

## Rotation

`callharbor rotate-key --new-key-file <path>` re-encrypts every stored secret, including ChatGPT sign-in credentials, and every complete or partial recording under a new master key. It runs offline. Replacing the key file without running `rotate-key` makes stored secrets and recordings unreadable, so never change `CALLHARBOR_MASTER_KEY_PATH` first.

`rotate-key` refuses to run when the server is running, when a restore or rotation marker exists, when the data directory has no database, when any call is unfinished, or when any recording is still in progress.

Run the steps from the install directory. `~/callharbor` is the published-release install directory; a source build uses its checkout. Steps that write under `/var/lib/callharbor` need `sudo`.

Before you start, run `env | grep '^CALLHARBOR_' | cut -d= -f1`. Unset each name it prints, because an exported value overrides `.env` in every Compose command below. The expected output is nothing.

Shell variables are set in steps 1, 2 and 6, and used in later steps. `ROTATED` is set in step 5. Use one shell for the whole rotation. If the shell was closed, set each variable again with the value printed earlier: `NEW_KEY` to the path printed in step 1, `ROT` to the UTC time in that file name, `KEYNAME` to the name printed in step 2, `OLD_KEY` to the path printed in step 6, and `ROTATED=yes` only if step 5 printed it. Never guess a path.

1. **Create the new key file.** The name includes a UTC time, so a second rotation never reuses the first file. The `set -C` option makes the command fail rather than overwrite an existing file. The key is not printed:

   ```sh
   cd ~/callharbor
   ROT=$(date -u +%Y%m%dT%H%M%SZ)
   NEW_KEY="/var/lib/callharbor/master-next-$ROT.key"
   echo "new key file: $NEW_KEY"
   sudo bash -c 'set -euo pipefail; set -C; umask 077; openssl rand -base64 32 > "$1"; chown 65532:65532 "$1"; chmod 0400 "$1"' _ "$NEW_KEY"
   sudo stat -c 'owner=%u:%g mode=%a' "$NEW_KEY"
   sudo base64 -d "$NEW_KEY" | wc -c
   ```

   Expected: the `echo` prints the path, `stat` prints `owner=65532:65532 mode=400`, and `wc` prints `32`. If `openssl` reports that the file exists, stop. Do not delete it: an earlier rotation may have used it. Use a new `ROT` value, or read [Interrupted rotation](#interrupted-rotation).

2. **Copy the new key off-host.** Do this before step 5. If the rotation completes and the only copy of the new key is on this host, a host failure loses the data. Replace `backup-user@backup-host` with your login and that machine's name. The key is streamed over SSH and never printed. The remote shell refuses to overwrite a file:

   ```sh
   KEYNAME="callharbor-master-next-$(hostname -s)-${ROT:?set ROT from step 1}.key"
   echo "off-host key name: $KEYNAME"
   (
     set -euo pipefail
     : "${NEW_KEY:?set NEW_KEY from step 1}"
     sudo test -s "$NEW_KEY"
     sudo -v
     sudo cat "$NEW_KEY" | ssh backup-user@backup-host "umask 077 && set -C && cat > \"\$HOME/$KEYNAME\""
   )
   ```

   Then compare the hashes. Both must print the same 64 characters:

   ```sh
   sudo sha256sum "$NEW_KEY" | cut -c1-64
   ssh backup-user@backup-host "sha256sum \"\$HOME/$KEYNAME\" | cut -c1-64"
   ```

   If the two values differ, or either is empty, the copy failed. Remove the partial remote file, then run the copy command again:

   ```sh
   ssh backup-user@backup-host "rm -f -- \"\$HOME/$KEYNAME\""
   ```

   The copy follows [Back up the master key](docker.md#back-up-the-master-key), with the file name and path changed. Keep it with the old key's copy.

3. **Stop the service.**

   ```sh
   docker compose stop callharbor
   docker compose ps
   ```

   Expected: `callharbor` is not running. If it still runs, read `docker compose logs callharbor`, fix the cause and stop it again. Do not continue while it runs.

4. **Take an offline backup of the data at rest.**

   ```sh
   docker compose run --rm --no-deps callharbor backup --out /backups
   ```

   Expected: a one-line JSON summary and exit 0. This backup needs the **old** key to restore. If the command exits non-zero, do not run step 5. If it refuses with a key error, fix the key first.

5. **Rotate.** The new key file is mounted read-only for this command only. `.env` still names the old key:

   ```sh
   ROTATED=no
   (
     set -euo pipefail
     : "${NEW_KEY:?set NEW_KEY from step 1}"
     sudo test -s "$NEW_KEY" || { echo 'refusing: NEW_KEY does not name a key file' >&2; exit 1; }
     docker compose run --rm --no-deps -v "$NEW_KEY":/run/secrets/new-master.key:ro callharbor rotate-key --new-key-file /run/secrets/new-master.key
   ) && ROTATED=yes || echo 'rotate-key did not exit 0: do not run step 6' >&2
   echo "ROTATED=$ROTATED"
   ```

   Expected: a JSON summary with counts only, then `ROTATED=yes`. The summary includes `secrets_rotated`, `recordings_rewritten`, `failed_recording_files_left` and `damaged_copies_left`. Non-zero values for the last two are explained in [What rotation does not cover](#what-rotation-does-not-cover).

   If the command exits non-zero, do not start the service and do not change `.env`. For a refusal, fix the named cause and run this step again. If it stopped partway, or you lost its output, read [Interrupted rotation](#interrupted-rotation).

6. **Switch the key path and start the service.** Do this only after step 5 exited 0. The old path is saved first, so step 9 can check it:

   ```sh
   OLD_KEY=$(sed -n 's/^CALLHARBOR_MASTER_KEY_PATH=//p' .env)
   echo "old key file: $OLD_KEY"
   (
     set -euo pipefail
     : "${NEW_KEY:?set NEW_KEY from step 1}"
     [ "${ROTATED:-}" = yes ] || { echo 'refusing: step 5 did not exit 0' >&2; false; }
     [ "$OLD_KEY" != "$NEW_KEY" ] || { echo 'refusing: the new key is the active key already' >&2; false; }
     sed -i "s|^CALLHARBOR_MASTER_KEY_PATH=.*|CALLHARBOR_MASTER_KEY_PATH=$NEW_KEY|" .env
     [ "$(grep -Fxc "CALLHARBOR_MASTER_KEY_PATH=$NEW_KEY" .env)" -eq 1 ] || { echo 'refusing: .env does not name the new key' >&2; false; }
     docker compose config --quiet
     docker compose up -d --force-recreate callharbor
     docker inspect "$(docker compose ps -q callharbor)" --format '{{range .Mounts}}{{.Source}} -> {{.Destination}}{{println}}{{end}}' | grep '/run/secrets/master.key'
   )
   ```

   Expected: the mount line shows the new key path as the source of `/run/secrets/master.key`, and the service starts. `--force-recreate` is required: a container that was only stopped keeps the key it was created with, and it restarts against the old key. If the server refuses to start with `the configured master key does not match this database`, the mounted key is not the key of this database. Compare the mount line with the path from step 1, correct `.env`, and run `docker compose up -d --force-recreate callharbor` again.

7. **Check readiness.**

   ```sh
   curl -fsS http://127.0.0.1:8080/readyz
   ```

   Expected: `{"status":"ready"}`. Use your `CALLHARBOR_HOST_PORT` if you changed it. After a rotation the database holds a key check, and startup refuses a key that does not match it. So `ready` shows that the active key matches the database. It does not show that every stored secret decrypts. The [restore drill](backup-restore.md#restore-drill) does that, because restore decrypts every secret and recording without contacting a provider.

8. **Take a fresh backup.** It needs the **new** key:

   ```sh
   docker compose exec callharbor /usr/local/bin/callharbor backup --out /backups
   ```

   Expected: a one-line JSON summary and exit 0. `exec` runs inside the started container, so the binary is called by its full path. Copy this backup off-host, as described in [Check and copy a backup off-host](backup-restore.md#check-and-copy-a-backup-off-host).

9. **Keep the old key until it is no longer needed.** Backups from step 4 need the old key, and so do the failed recording files and damaged copies the rotation left behind (see [What rotation does not cover](#what-rotation-does-not-cover)). Keep `$OLD_KEY` and its off-host copy until all of these are true:

   - every backup taken before the rotation has been removed, as described in [Expired data and backups](backup-restore.md#expired-data-and-backups),
   - no data volume that you keep, such as one left by a restore or rollback, still needs the old key,
   - `failed_recording_files_left` and `damaged_copies_left` are zero, or retention has removed those files.

   When all are true, check the paths. This block deletes nothing. It stops if the old path is still the active one:

   ```sh
   (
     set -euo pipefail
     : "${OLD_KEY:?set OLD_KEY to the path printed in step 6}"
     cd ~/callharbor
     ACTIVE=$(sed -n 's/^CALLHARBOR_MASTER_KEY_PATH=//p' .env)
     echo "active key in .env: $ACTIVE"
     echo "old key to remove:  $OLD_KEY"
     [ -n "$ACTIVE" ] && [ "$OLD_KEY" != "$ACTIVE" ] || { echo 'refusing: the old key is the active key' >&2; exit 1; }
     sudo ls -l -- "$OLD_KEY"
   )
   ```

   Expected: two different paths, then the old file. Check that it is the file you mean to remove, then run `sudo rm -- "$OLD_KEY"` yourself. This cannot be undone. Delete the off-host copy separately.

### Interrupted rotation

If `rotate-key` stops partway, for example after a crash, a reboot or a full disk, the data directory holds `.key-rotation-in-progress`. The server and `backup` refuse to run while it exists.

1. Confirm the service is stopped: `docker compose ps` shows no running `callharbor`.
2. Set `NEW_KEY` to the path that the interrupted run used. Leave `.env` naming the old key. Run step 5 again, unchanged. The command resumes from the marker and refuses a different new key.
3. When step 5 exits 0, continue at step 6.

**If step 5 now reports `the old key does not match this database`**, and `.env` still names the key that was active before the rotation, the first run probably finished and only its result was lost. The command also prints `the rotation did not finish` in this case; ignore that line. Set `ROTATED=yes` and continue at step 6. This is safe to try: a rotated database stores a check of its key, so the server refuses to start if the new key is not the right one. Step 6 can finish without an error even with a wrong key, so only `ready` in step 7 shows that the key is right. The counts of files left under the old key are lost in this case, so keep the old key.

If step 7 does not report `ready` and the log says that the key does not match, the database uses a key from an earlier rotation:

1. Run `docker compose stop callharbor`. Keep every key file.
2. List the possible keys: `sudo ls -l /var/lib/callharbor`. Include `master.key`, every `master-next-*.key`, and any key file that you used before under another name or in another directory.
3. For each one, set `NEW_KEY` to its path and `ROTATED=yes`, then run steps 6 and 7. Stop the service again before you try the next one.
4. When step 7 reports `ready`, `.env` names the right key. The rotation you wanted has not happened yet. To do it now, set `NEW_KEY` back to the path from step 1 and continue at step 3 of [Rotation](#rotation).

If no key works, look for the key among your off-host copies. Do not generate a new one.

Do not start the server, run `backup`, or restore into this data volume while the marker exists. Do not delete the marker by hand. If the resumed run keeps failing, keep everything as it is, and keep the error message for your report.

### What rotation does not cover

- Failed recordings that still have a file, and `.damaged` copies left by recovery, stay encrypted under the old key. The summary reports them as `failed_recording_files_left` and `damaged_copies_left`. The server does not serve them, and restore does not verify them. Keep the old key until retention removes them. A deleted recording has no file, so nothing is left to rotate.
- Stream URL tokens are derived from the master key, so they change with it. Live calls therefore block rotation.

## Secret values in the API

The API accepts secret values but never returns them. The rules below are the security boundary. Field lists and request formats are in [ai-profiles.md](ai-profiles.md) and [api.md](api.md).

- **Provider API keys** are write-only. They are stored encrypted, and reads return only whether a key is set (`has_api_key`). Validation errors use fixed codes and never show provider error text.
- **Keep secrets out of `instructions` and headers.** The AI profile `instructions` field is stored in plain text, not encrypted, and so are header values. Neither is a place for a credential.
- **Telephony keys** are stored as secrets with the purposes `telnyx_api_key` and `telnyx_webhook_public_key`. They are sealed like any other secret and are never returned.
- **Creating a secret.** `POST /api/secrets` accepts only the telephony purposes and `ai_api_key`. A value may be up to **4096 bytes**. It needs the session and the CSRF token. `GET /api/secrets` lists metadata only: ID, name, purpose and timestamps.
- **Users see only their own secrets.** Another user's secret ID returns not-found.
- **Endpoints must use `wss://`.** `ws://` is accepted only for a loopback address.

### Custom headers are not encrypted

AI profile header names are returned, but header **values** are write-only and are stored in plain text, not encrypted. Use headers only for non-secret values, such as a tenant or routing label. Do not put an API key, token or password in a header.

The API refuses `Authorization`, WebSocket and hop-by-hop headers. That guard does not catch every credential, so the rule still applies: put the provider key in the secret field, never in a header.

### Endpoint safety (SSRF)

Provider endpoints are checked at connection time against the resolved IP address, not only the name in the URL. By default, connections to private, loopback, link-local and cloud-metadata addresses are refused, and redirects are not followed. This blocks a profile owner from pointing a profile at an internal host.

A self-hosted gateway on a private network is allowed only when the operator lists its address or prefix in `CALLHARBOR_AI_PRIVATE_NETWORKS`. See [configuration.md](configuration.md#ai-endpoints). That setting is a deployment decision. A profile owner cannot change it.

## ChatGPT credentials

A user who signs in with ChatGPT has one secret with the purpose `chatgpt_credentials`. Its value holds the sign-in tokens. The ID token is not stored.

- **Encrypted and never returned.** It is sealed with the master key like every other secret.
- **Not creatable through the API.** `POST /api/secrets` refuses this purpose with `400 invalid_input`. Only the ChatGPT connection writes it.
- **Size bound.** One value may be up to **16384 bytes**.
- **Never an AI key.** An AI profile cannot use it as its API key. A `chatgpt` profile reads it only through the owner's ChatGPT connection.
- **Owner only.** A grant never shares it.
- **Replaced on refresh, deleted on disconnect.** A successful refresh replaces the value in place. Disconnecting deletes it, and so does a refresh the provider rejects for good. Local state is cleared even when remote revocation is not confirmed.
- **Covered by rotation and backup.** [Rotation](#rotation) re-encrypts it, and a backup that holds it needs the key that encrypted it.

To remove a stored sign-in, disconnect the account in the web UI, or call `DELETE /api/v1/chatgpt-connection`. See [api.md](api.md#chatgpt-account) and [ai-profiles.md](ai-profiles.md#chatgpt-account-sign-in-with-chatgpt).
