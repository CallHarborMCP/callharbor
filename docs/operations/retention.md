# Retention

This guide describes how long CallHarbor keeps recordings, transcripts, audit events and other data, and how that data is removed. It documents only behavior in the current code.

Recording is off by default. Retention settings never turn it on, and no retention setting, restore or migration changes a user's recording opt-in. An owner's choice to leave recording off is never overridden.

## Settings

Set these in the container environment. An invalid value stops startup and the error names the variable.

| Variable | Default | Bounds | Meaning |
| --- | --- | --- | --- |
| `CALLHARBOR_RECORDING_RETENTION_DEFAULT_DAYS` | `30` | 1 to 3650, not above the recording maximum | Recording days given to each new user |
| `CALLHARBOR_RECORDING_RETENTION_MAX_DAYS` | `365` | 1 to 3650 | Installation maximum for recording days |
| `CALLHARBOR_TRANSCRIPT_RETENTION_DEFAULT_DAYS` | `90` | 1 to 3650, not above the transcript maximum | Transcript days given to each new user |
| `CALLHARBOR_TRANSCRIPT_RETENTION_MAX_DAYS` | `365` | 1 to 3650 | Installation maximum for transcript days |
| `CALLHARBOR_AUDIT_RETENTION_DAYS` | `365` | 1 to 3650 | Days audit events are kept |
| `CALLHARBOR_RETENTION_INTERVAL` | `1h` | `1m` to `24h` | How often the retention sweep runs, as a Go duration |
| `CALLHARBOR_BACKUP_RETENTION_DAYS` | `30` | 1 to 3650 | Days finished backups are kept; see [backup-restore.md](backup-restore.md) |

## Effective retention per user

Each user stores a recording window and a transcript window. The effective window is the smaller of the stored value and the installation maximum:

- effective = min(user's stored value, admin maximum)

New users are created with the configured default values. A user can change their own values through the preference API (below). A user cannot exceed the installation maximum.

## When the sweep runs

The sweep runs once at startup, before the HTTP listener opens, so expired data is not served after a restart. It then runs every `CALLHARBOR_RETENTION_INTERVAL`. The sweep does not decrypt anything and does not need the master key. Each pass also removes stale `.restore-*` staging directories left by a killed restore, and reports the count as `staging_dirs_removed`.

Recording and transcript passes handle at most 500 rows each per pass. The audit, session, receipt and throttle cleanups are single statements that remove every row past its cutoff. A failed category is counted and logged, and the next category still runs. The pass never deletes a recording that is still in progress (`recording` status) or a call that has not reached a terminal state.

## What is deleted

| Data | Removed when | What happens |
| --- | --- | --- |
| Recording file and its `.damaged` copy | The recording's `expires_at` has passed, or its `created_at` is older than the recording maximum | The files are removed, then the row becomes `deleted`. The row keeps its byte count, duration and digest, and stays while its call is retained. |
| Call transcript, events and brief | The call ended and the owner's transcript window has passed, and a non-deleted recording still exists | The text is removed. The call row and the recording row stay until the recording expires. |
| Whole call | The call ended, the transcript window has passed, and no non-deleted recording exists | The call row, transcript, events, brief and any `deleted` recording row are removed together. |
| Audit events | Older than `CALLHARBOR_AUDIT_RETENTION_DAYS` | Removed. |
| Expired or revoked sessions | More than 24 hours after expiry or revocation | Removed. |
| Webhook receipts | Older than 7 days | Removed. |
| Login throttle records | Unchanged for more than 24 hours | Removed. Their window and lockout are 15 minutes, so they no longer affect login. |
| Orphan recording files | Older than 24 hours and with no recording row | Removed. |
| Write-probe files left by an interrupted start | Older than 1 hour | Removed. |

Changing a recording window recomputes `expires_at` for that owner's finalized recordings, measured from each recording's `created_at`.

**Recordings left in `recording` status.** A recording that a crash left in `recording` status is settled by startup recovery, which needs the master key to authenticate the file. Without a key at startup, recovery cannot settle these rows, so they stay in `recording`. The sweep does not expire them and does not remove their call, because they are not terminal. They stay that way until a start with the right key settles them.

**Idempotency keys.** A `POST /api/v1/calls` key is honored while its call row exists. A replay returns the stored call. Once the transcript window has passed and the brief is purged, the call row can remain (for example, while its recording is kept). A replay of its key then returns `409` `conflict` with the reason `idempotency_key_expired`, not a server error. The retry cannot be compared with the original request, so it is not treated as a duplicate. Start a new call with a new key.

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

`GET /api/v1/storage` returns database and recording sizes, recording rows by status, the retention policy in effect, the sweep interval in seconds and the last sweep summary. It is administrator-only and never returns a filesystem path. It is described in [api.md](api.md#storage-usage).

## Logs

Each pass writes one summary line with counts only: recordings deleted and skipped, calls purged, content purged, sessions, receipts, throttles, orphan files and probes removed, and the error count. A recording whose stored path does not match its id is skipped with a warning that carries the recording id. The logs never carry a call id, path, transcript or audio.

## Related

- [backup-restore.md](backup-restore.md): backups, restore and upgrades. Expired data remains in older backups until those backups are pruned.
- [recording-encryption.md](../security/recording-encryption.md): how recording files are stored.
- [docker.md](docker.md): container configuration.
