# Backup, restore and upgrades

This guide covers backing up a CallHarbor data directory, restoring it, upgrading the image and rolling back. It documents only behavior in the current code. The master key is not part of a backup. See [secrets.md](secrets.md).

The Docker commands below were not exercised in CI. They use the same `backup` and `restore` subcommands that the Go tests cover.

## What a backup contains

A backup is a directory named `callharbor-backup-<UTC timestamp>`, for example `callharbor-backup-20261201T093000Z`. It holds:

- `callharbor.db`: a consistent snapshot taken with SQLite `VACUUM INTO`. The live server can keep running while it is taken.
- The recording files for every recording row that is not `deleted`, including any `.damaged` copy.
- `manifest.json`: the format name and version, the schema version, the app version, the creation time, and a SHA-256 and size for every file. It also has the secret and recording counts and, when a master key is configured, a key check value. A backup of data that holds secrets or recordings always has a key check, because `backup` refuses to run without the key.

The backup does **not** contain the master key. Store the key separately from the backup. A backup that holds secrets or recordings cannot be restored without the key that encrypted them.

The key check is an HKDF-SHA256 fingerprint of the key. It lets restore refuse a wrong key before it writes anything. It reveals nothing useful about the key.

The output directory must be outside the data directory. A backup refuses to write inside it.

Backups are written in a staging directory, `.callharbor-backup-<timestamp>.partial`. The manifest is written last, and the directory is renamed into place only after every file is in place. A failed backup leaves no new entry.

## Creating a backup

The CLI has two subcommands, `backup` and `restore`. Each prints a one-line JSON summary on success. Exit codes are `0` for success, `1` for a failure and `2` for a usage error.

### Online, from the running container

The container must have a backup volume mounted at `/backups`, which must be writable by UID 65532. A new named volume is owned by root, so give it to that user first. For example, with any image that has `chown`:

```sh
docker volume create callharbor-backups
docker run --rm -v callharbor-backups:/backups debian:bookworm-slim chown 65532:65532 /backups
```

Start the container with both volumes and the master key, the same way you configured it for the server (see [secrets.md](secrets.md)):

```sh
docker run -d \
  --name callharbor \
  --restart unless-stopped \
  -p 127.0.0.1:8080:8080 \
  -v callharbor-data:/data \
  -v callharbor-backups:/backups \
  -v /etc/callharbor/master.key:/run/secrets/master.key:ro \
  -e CALLHARBOR_MASTER_KEY_FILE=/run/secrets/master.key \
  callharbor:local
```

Then take a backup:

```sh
docker exec callharbor /usr/local/bin/callharbor backup --out /backups
```

The database snapshot is consistent while the server keeps taking writes. Recording files that are still in progress are copied, and startup recovery settles them on the next start. The key is required: without `CALLHARBOR_MASTER_KEY_FILE` (or `CALLHARBOR_MASTER_KEY`) in the container, the backup is refused when the data holds any secret or recording. For a backup with no writes in progress, use the offline form.

### Offline, with the server stopped

```sh
docker stop callharbor
docker run --rm \
  --env-file /etc/callharbor/callharbor.env \
  -v callharbor-data:/data \
  -v callharbor-backups:/backups \
  -v /etc/callharbor/master.key:/run/secrets/master.key:ro \
  -e CALLHARBOR_MASTER_KEY_FILE=/run/secrets/master.key \
  callharbor:local backup --out /backups
docker start callharbor
```

`backup` and `restore` read the same environment as the server, through the same configuration loader. Pass the server's env file, the same one you use to start the container, so that `CALLHARBOR_BACKUP_RETENTION_DAYS` and the other settings match. Without it, pruning uses the default of 30 days. To set the retention for one run, add `--retention-days N` (1 to 3650) to the `backup` command. The flag overrides `CALLHARBOR_BACKUP_RETENTION_DAYS` for that run only.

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

Rows in `failed` or `recording` status are copied but not authenticated during restore. `failed` files are kept as evidence and never served. Startup recovery settles `recording` rows.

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
- A recordings tree with no database and no marker is not something restore created. Restore refuses it, and you must empty the volume first.
- While the `.restore-in-progress` marker exists, the server refuses to start and says so. It checks the marker before it opens the database. To finish, re-run `callharbor restore --from <backup>` into the same volume, then start the server. A marker next to a database is different: it is left by a restore that finished but could not remove its marker, or by a commit interrupted after the database moved. Check the database, then remove the marker by hand.

## Restoring

Restore into a new, empty volume, then switch the container to it. Do not remove the existing data volume first: it stays intact until the new one is verified and running. Stop the server first:

```sh
docker stop callharbor
docker volume create callharbor-restored
docker run --rm \
  -v callharbor-restored:/data \
  -v callharbor-backups:/backups \
  -v /etc/callharbor/master.key:/run/secrets/master.key:ro \
  -e CALLHARBOR_MASTER_KEY_FILE=/run/secrets/master.key \
  callharbor:local restore --from /backups/callharbor-backup-<timestamp>
```

Replace `<timestamp>` with the backup directory name. Use the same master key that encrypted the backup. A different key is refused before any data is written.

Then start the container on the restored volume. Remove the old container first, and keep the old volume until the restore is confirmed. The command below passes your usual env file, so the retention settings match production. The first sweep runs before the listener opens. Without the env file it would use the default maximums, and it could delete data you configured to keep longer. The `-e CALLHARBOR_PUBLIC_URL=` flag sets the URL to an empty value, which means unset, and overrides any value in the file because Docker applies `-e` after `--env-file`. With the URL unset, the call worker and webhook ingress are not started for this first start. Add the URL back only after you have reviewed the restored calls:

```sh
docker rm callharbor
docker run -d \
  --name callharbor \
  --restart unless-stopped \
  --env-file /etc/callharbor/callharbor.env \
  -e CALLHARBOR_PUBLIC_URL= \
  -p 127.0.0.1:8080:8080 \
  -v callharbor-restored:/data \
  -v /etc/callharbor/master.key:/run/secrets/master.key:ro \
  -e CALLHARBOR_MASTER_KEY_FILE=/run/secrets/master.key \
  callharbor:local
```

> **Warning: calls on restored data.** When `CALLHARBOR_PUBLIC_URL` is set, the server starts its call worker. At startup the worker does two things to the restored database:
>
> - It dials calls that were **queued** in the snapshot.
> - It sends hangups to Telnyx for calls that were **live** when the backup was taken, and marks them ended.
>
> A backup taken from a running server can therefore cause calls to be placed, or ended, after a restore. Start restored data without `CALLHARBOR_PUBLIC_URL` first, review the calls, and only then set it. Without `CALLHARBOR_PUBLIC_URL` the worker and the webhook ingress are not started.

## Restore drill

Test a restore before you need one. The drill must use a separate volume, never the production volume, and it must run **without** `CALLHARBOR_PUBLIC_URL`. Without that setting the call worker and the webhook ingress are not started, so the drill cannot dial or hang up any call.

1. Create a new empty volume, `callharbor-drill`, and restore the newest backup into it, using the master key:

   ```sh
   docker volume create callharbor-drill
   docker run --rm \
     -v callharbor-drill:/data \
     -v callharbor-backups:/backups \
     -v /etc/callharbor/master.key:/run/secrets/master.key:ro \
     -e CALLHARBOR_MASTER_KEY_FILE=/run/secrets/master.key \
     callharbor:local restore --from /backups/callharbor-backup-<timestamp>
   ```

2. Start a drill container from that volume on a different loopback port, for example `-p 127.0.0.1:18080:8080`, with the same master key. Pass the server's env file so the retention settings match production, and then set `CALLHARBOR_PUBLIC_URL` to empty, which keeps it unset. The first sweep then cannot delete data you configured to keep longer:

   ```sh
   docker run -d \
     --name callharbor-drill \
     --env-file /etc/callharbor/callharbor.env \
     -e CALLHARBOR_PUBLIC_URL= \
     -p 127.0.0.1:18080:8080 \
     -v callharbor-drill:/data \
     -v /etc/callharbor/master.key:/run/secrets/master.key:ro \
     -e CALLHARBOR_MASTER_KEY_FILE=/run/secrets/master.key \
     callharbor:local
   ```
3. Sign in as an administrator. Validate one telephony profile. Download the audio of one recording.
4. Stop and remove the drill container, then remove `callharbor-drill`.

## Upgrades

1. Take a backup of the current version, as above.
2. Start the new image on the same data volume. Migrations run at startup, before the listener opens.
3. Check `GET /readyz` and sign in.

## Rollback

Down-migrations do not run automatically. The previous binary refuses a database with a newer schema, and it refuses a backup with a newer schema on restore. To roll back:

1. Stop the new container.
2. Restore the backup taken before the upgrade into an empty volume.
3. Run the previous image on that volume.

The AI profile grants schema (migration 0015) cannot be rolled back in place: its down migration refuses while any call uses an AI profile granted to a user other than the call's owner, so rolling back means restoring the backup taken before the upgrade.

## Expired data and backups

A backup contains data that was live when it was taken, including data that has since expired. It stays in older backups until backup pruning removes them. After a restore, the first startup sweep deletes anything that has already expired before the listener opens. See [retention.md](retention.md).

## Losing the master key

If the master key is lost, every stored secret and every recording is unrecoverable. A backup without its key cannot be decrypted. Keep the key in a separate, access-controlled location from the backups.

Master key rotation is not automated in this release. See the rotation sections of [secrets.md](secrets.md#rotation) and [recording-encryption.md](../security/recording-encryption.md#rotation).
