# Retention

This guide describes what CallHarbor deletes, when it deletes it, and how to check and change the limits. Recording is off by default. Retention settings never turn it on, and no retention setting, restore or migration changes a user's recording choice.

## Settings

The retention settings, their defaults and their bounds are in [configuration.md](configuration.md#retention-and-backups). Put them in the runtime settings file, not in `.env`. Users set their own windows in the web app, described in the [user guide](user-guide.md#set-how-long-data-is-kept). Apply a change from the install directory with:

```sh
docker compose config --quiet && docker compose up -d
```

An invalid value stops startup, and the error names the variable. Check the effective values with the [administrator view](#administrator-view).

## Effective windows

Each user stores a recording window and a transcript window. The effective window is the smaller of the stored value and the installation maximum:

- effective = min(user's stored value, installation maximum)

New users get the configured defaults. A user can change their own windows with the [preference API](#preference-api), but never above the installation maximum.

## When the sweep runs

The sweep runs once at startup, before the HTTP listener opens, so expired data is not served after a restart. It then runs every `CALLHARBOR_RETENTION_INTERVAL`. A failed startup pass is logged, and startup continues.

The sweep does not decrypt anything and does not need the master key. Each pass also removes `.restore-*` staging directories left by a killed restore.

Recording and transcript passes handle at most 500 rows each per pass. The audit, session, receipt and throttle cleanups remove every row past their cutoff in one statement. A failed category is counted and logged, and the next category still runs. A pass never deletes a recording that is still in progress, or a call that has not ended.

## What is deleted

| Data | Removed when | What happens |
| --- | --- | --- |
| Recording file and its `.damaged` copy | The recording's `expires_at` has passed, or its `created_at` is older than the installation's recording maximum | The files are removed, then the row becomes `deleted`. The row keeps its byte count, duration and digest, and stays while its call is kept. |
| Transcript, events and brief | The call ended, the owner's transcript window has passed, and a non-deleted recording still exists | The text is removed. The call and recording rows stay until the recording expires. |
| Whole call | The call ended, the transcript window has passed, and no non-deleted recording exists | The call row, transcript, events, brief and any `deleted` recording row are removed together. |
| Audit events | Older than `CALLHARBOR_AUDIT_RETENTION_DAYS` | Removed. |
| Expired or revoked sessions | More than 24 hours after expiry or revocation | Removed. |
| Webhook receipts | Older than 7 days | Removed. |
| Login throttle records | Unchanged for more than 24 hours | Removed. |
| Orphan recording files | Older than 24 hours, with no recording row | Removed. |
| Write-probe files left by an interrupted start | Older than 1 hour | Removed. |

Changing a recording window recomputes `expires_at` for that owner's finalized recordings, measured from each recording's `created_at`.

**Recordings in `recording` status.** A crash can leave a recording in `recording` status. Startup recovery settles it, and that needs the master key to authenticate the file. Without a key, these rows stay in `recording`. The sweep does not expire them, and does not remove their call, because the call is not finished.

**Idempotency keys.** A `POST /api/v1/calls` key is honored while its call row exists. If the transcript window has passed but a kept recording keeps the call row, a replay returns `409` with `idempotency_key_expired`, and the retry places no call. If the whole call row has been removed, the key is no longer known: a replay with that key places a new call. Do not replay an old request after its call may have been purged, because it can dial the number again. See [api.md](api.md#idempotency).

## Lowering a limit

Lowering a limit is irreversible, and it applies to data already stored. Take the backup first, as the next paragraph says.

The installation maximums and the audit window are read from the settings at startup. Changing them takes effect only when the service restarts. The sweep runs once at startup, before the listener opens, so the deletion happens during that restart, not at the next interval:

- Lowering the **installation maximum** starts to delete everything older than the new value at that startup, and caps every user's effective window at once.
- Shortening the **audit** window deletes audit events older than the new value at that startup.
- Lowering a **user's window** happens through the preference API. It recomputes that user's recording expiry at once. The recordings are deleted by a later sweep pass, at the next interval.

A default cannot be above its maximum, or the server does not start. If you lower `CALLHARBOR_RECORDING_RETENTION_MAX_DAYS` below 30 or `CALLHARBOR_TRANSCRIPT_RETENTION_MAX_DAYS` below 90, also set the matching `_DEFAULT_DAYS` to the new maximum or less in the same edit. If you already set a default, compare with your own value.

A pass removes at most 500 recording rows and at most 500 calls for transcript expiry. A large lowering therefore clears over several passes: the first pass removes the first 500 rows, and each later pass removes the next 500. Between passes, read `last_sweep` and `recordings_by_status` in the [administrator view](#administrator-view) to see the progress.

**Before you lower any limit, take a backup and copy it off-host.** Follow [Creating a backup](backup-restore.md#creating-a-backup). The backup keeps the deleted data until backup pruning removes it, so it is the only way to recover from a mistake.

**To recover, put the old limits back before you start the restored service.** The server deletes expired data as soon as it starts, so a limit that is still too low deletes the restored data again. Use a backup from before the change. Data that has passed its normal window since then is still deleted. [Restoring](backup-restore.md#restoring), step 5, says where to set them. See [Expired data and backups](backup-restore.md#expired-data-and-backups).

To check the result, use the [administrator view](#administrator-view) and the sweep summary line in the logs. The next sweep runs at the interval set by `CALLHARBOR_RETENTION_INTERVAL`, or at the next startup.

## Preference API

The signed-in user reads and changes their own windows. Both endpoints are self-only and session-authenticated.

- `GET /api/preferences/retention` returns the stored and effective values, the installation maximums and the audit window:

  ```json
  {
    "recording_retention_days": 30,
    "transcript_retention_days": 90,
    "effective_recording_retention_days": 30,
    "effective_transcript_retention_days": 90,
    "max_recording_retention_days": 365,
    "max_transcript_retention_days": 365,
    "audit_retention_days": 365
  }
  ```

- `PUT /api/preferences/retention` takes strict JSON with both fields required: `{"recording_retention_days": N, "transcript_retention_days": N}`. Each value must be between 1 and the installation maximum for its kind. Otherwise the request gets `400` `invalid_input`. `PUT` requires the CSRF header. The response has the same shape as `GET`. Each change writes a `retention.preference_changed` audit event with the before and after values only.

The recording opt-in is separate. Changing retention never changes it.

## Administrator view

`GET /api/v1/storage` returns database and recording sizes, recording rows by status, the retention policy in effect, the sweep interval in seconds and the last sweep summary. It is administrator-only and never returns a filesystem path. The fields are described in [api.md](api.md#storage-usage).

To check the last sweep, read `last_sweep` in that response. It holds counts such as `recordings_deleted`, `calls_purged`, `staging_dirs_removed` and `errors`.

## Logs

Each pass writes one summary line, `retention pass finished`, with counts: recordings deleted and skipped, calls and call content purged, receipts, throttles, orphan files and probes removed, staging directories removed, and the error count. The session count is logged as `[REDACTED]`, because the logger hides any key whose name contains `session`. The count is still in `last_sweep` in the storage view. A recording whose stored path does not match its id is skipped with a warning that carries the recording id. The logs never carry a call id, path, transcript or audio.

Find the line with:

```sh
docker compose logs callharbor | grep 'retention pass finished' | tail -n 1
```

Expected: one JSON line, for example `{"time":"…","level":"INFO","msg":"retention pass finished","recordings_deleted":0,…}`. No output means no sweep has finished since the container started. Wait for the next interval, or restart the service.

## Related

- [backup-restore.md](backup-restore.md): backups, restore and upgrades. Expired data remains in older backups until they are pruned.
- [recording-encryption.md](../security/recording-encryption.md): how recording files are stored.
- [docker.md](docker.md): the container setup.
