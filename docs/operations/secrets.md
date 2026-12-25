# Secrets and the master key

CallHarbor stores user telephony and AI API keys, and each user's ChatGPT sign-in tokens, encrypted at rest. Each secret is sealed with AES-256-GCM under one **master key** that you supply. The master key is never stored in the database, never logged and never returned by any API. This guide documents only behavior that exists in the current code.

## Key management: what you must do

1. **Generate a key.** A 32-byte random value, base64-encoded:

   ```sh
   openssl rand -base64 32
   ```

2. **Store it in a file with strict permissions** owned by the user the server runs as (UID 65532 in the Docker image). Create the file under a restrictive umask so it is never readable by others:

   ```sh
   (umask 077 && printf '%s' 'PASTE_BASE64_KEY_HERE' > /etc/callharbor/master.key)
   chown 65532:65532 /etc/callharbor/master.key
   chmod 0400 /etc/callharbor/master.key
   ```

   Then point the server at it:

   ```sh
   CALLHARBOR_MASTER_KEY_FILE=/etc/callharbor/master.key
   ```

3. **Fallback: environment variable.** `CALLHARBOR_MASTER_KEY` holds the same base64 value directly. It works, but environment values are more widely visible (process listings, container inspection). Prefer the file.

If both are set, the file is used and the environment variable is ignored.

## Startup behavior (fail closed)

| Situation | Result |
| --- | --- |
| No key set, no stored secrets | Server starts. Writing a secret returns `503 secrets_unavailable`. |
| No key set, stored secrets exist | **Server refuses to start.** Set the key, or restore it from backup. |
| Key present but not valid base64, or not 32 bytes | Server refuses to start. The error never prints the key. |
| Key present | Secrets can be written and read. |

The server will not run with credentials it cannot decrypt, and it never writes a secret in clear text.

## Backup

The master key and the database must be backed up **together and kept consistent with each other**:

- A database backup **without** the matching master key cannot be decrypted.
- Keep separate, access-controlled off-host copies of the master key and backups; never store the only key copy alongside backups or on the same host.
- Test a restore: start the server against the restored database and the restored key, then confirm a known secret resolves.

The backup and restore commands, and the procedure for them, are in [backup-restore.md](backup-restore.md). A backup manifest records a key check, a one-way HKDF-SHA256 fingerprint of the master key. Restore compares the key you supply with that check and refuses a mismatched key before it writes any data. The check does not replace the key: the key is still required to decrypt secrets and recordings.

## Losing the key

**If the master key is lost, every stored secret is unrecoverable.** There is no recovery path and CallHarbor cannot decrypt the rows without it. Users would have to re-enter their Telnyx and AI API keys. Treat the key file as critical: back it up, restrict its access, and record where the copy lives.

## Rotation

`callharbor rotate-key --new-key-file <path>` re-encrypts every stored secret and every complete or partial recording under a new master key. It runs offline. Replacing the key file without running it makes the stored secrets and recordings unreadable, so never swap the key file first.

The procedure uses the Compose topology from [docker.md](docker.md): the service `callharbor`, the master key mounted as a Compose secret at `/run/secrets/master.key` from `CALLHARBOR_MASTER_KEY_PATH`, and the image running as UID/GID 65532.

1. Create the new key as a base64-encoded 32-byte value in a file, for example with `openssl rand -base64 32 > /abs/new-master.key`. Restrict it as you did the current key and make it readable by UID 65532, the same way the current key file is.
2. Stop the service: `docker compose stop callharbor`.
3. Take a backup while the data is at rest, and keep it: `docker compose run --rm --no-deps callharbor backup --out /backups`. See [backup and restore](backup-restore.md). Store a copy of the current key off-host with it.
4. Rotate. The new key file is mounted read-only for this one command only:

   ```bash
   docker compose run --rm --no-deps -v /abs/new-master.key:/run/secrets/new-master.key:ro callharbor rotate-key --new-key-file /run/secrets/new-master.key
   ```

   The command prints a JSON summary with counts only and exits 0 on success. It refuses to run while the server is up, while any call is not finished, or while any recording is still in progress.
5. Point `CALLHARBOR_MASTER_KEY_PATH` in `.env` at the new key file, then start the service: `docker compose up -d`.
6. Check readiness at `/readyz`, and confirm an existing secret still resolves, for example by opening an AI or telephony profile that has a key in the admin UI.
7. Take a fresh backup. A backup taken before the rotation needs the **old** key to restore, and a backup taken after needs the new key.
8. Keep the old key until every backup made before the rotation has expired. Then remove it from the host.

**If the rotation is interrupted,** the data directory holds a marker file, `.key-rotation-in-progress`. The server and `backup` refuse to run while it exists. To finish, stop the service and run step 4 again with the **same** old and new keys. The command resumes from the marker and refuses a different new key. Do not start the server, and do not restore over the directory, until the rotation has finished.

What the rotation does not touch:

- Failed recordings that still have a file, and `.damaged` copies left by recovery, stay encrypted under the old key. The summary reports both counts (`failed_recording_files_left`, `damaged_copies_left`). The server never serves them, and restore does not verify them. Keep the old key until the retention purge removes them. A deleted recording has no file, so it has nothing to rotate and is not counted.
- The stream tokens are derived from the master key, so they change with it. Calls that are not finished block the rotation for this reason.

The exact behavior is tested in `internal/keyrotate` (`TestRotateMovesSecretsAndRecordingsToNewKey`, `TestRotateCrashPointsConverge`, `TestRotateRefusesResumeWithDifferentKeys`, `TestRotateRefusesUnsafeStates`).

## AI profile fields

Each AI voice profile has these fields. The API key and the header values are write-only. The rest is stored and returned in plain text.

| Field | Stored | Notes |
| --- | --- | --- |
| `protocol` | plain | `realtime_ws` or `live_ws`. Explicit; never inferred from the model or URL. |
| `endpoint_url` | plain | `wss://` only. `ws://` is accepted only for a loopback address. |
| `model` | plain | Model identifier sent to the provider. |
| `voice` | plain | Voice identifier sent to the provider. |
| `instructions` | plain | Up to 8192 bytes. Do not put secrets here. |
| `headers` | plain | Non-secret custom headers. **Do not put credentials here** (see below). |
| `api_key` | write-only | The provider key, sent on create or update. It is sealed with the master key under the purpose `ai_api_key` and is never returned. Responses report only `has_api_key`. |
| `api_secret_id` | reference | Points to an existing `ai_api_key` secret you own. Responses do not return it. The key value is never in the profile. |

## ChatGPT credentials

A user who signs in with ChatGPT has one secret with the purpose `chatgpt_credentials`. Its plaintext is a JSON object holding the `access_token` and `refresh_token`. The ID token is not stored: nothing reads it, and the account is identified by the subject kept on the connection. It is sealed with the same master key and AES-256-GCM as every other secret, and it is never returned by any API.

- **Size bound.** One `chatgpt_credentials` value may be up to **16384 bytes**. Every other purpose is limited to 4096 bytes.
- **Not creatable through the API.** `POST /api/secrets` refuses the purpose with `400 invalid_input`. Only the ChatGPT connection service writes it.
- **Never an AI key.** It cannot be bound as an `ai_api_key`, so an AI profile cannot use it as a key. A `chatgpt` AI profile reads it only through the owner's ChatGPT connection.
- **Owner only.** It belongs to one user. A grant never shares it.
- **Replaced on refresh.** A successful token refresh replaces the whole credential value in place, so the access token, the rotated refresh token and the expiry change together.
- **Deleted when the sign-in ends.** Disconnecting deletes the secret. So does a refresh that the provider rejects for good, which moves the connection to `reauth_required`. Local state is cleared even when the remote revocation is not confirmed.
- **Covered by key rotation and backup.** `rotate-key` re-encrypts it with the other secret rows, and `backup` includes it. A backup holding it needs the master key that encrypted it, as with any other secret. See [Backup](#backup) and [Rotation](#rotation).

`GET /api/secrets` lists metadata for every secret you own, including a `chatgpt_credentials` row. The row shows only `id`, `name`, `purpose` and the timestamps, never the tokens. To remove the stored sign-in, disconnect the ChatGPT account in the web UI or with `DELETE /api/v1/chatgpt-connection`. See [ChatGPT account](ai-profiles.md#chatgpt-account-sign-in-with-chatgpt) and [api.md](api.md#chatgpt-account).

The same rule covers AI key values and header values: they are write-only. A profile read returns `has_api_key` and the sorted `header_names`, never a value. Replacing or clearing a key deletes the old secret when nothing else references it. Details and the full field list: [ai-profiles.md](ai-profiles.md).

### Custom headers are not secret

Header names are returned, but header values are write-only and are stored in plain text, not encrypted. Use them only for non-secret values such as a tenant or routing label. Do not put an API key, token or password in a header.

The API refuses `Authorization` and the WebSocket and hop-by-hop headers. That guard does not catch every credential, so the rule is still yours to follow: put the provider key in the secret field, never in a header.

### Endpoint safety (SSRF)

Provider endpoints are checked at connection time against the resolved IP address, not only the name in the URL. By default, connections to private, loopback, link-local and cloud-metadata addresses are refused, and redirects are not followed. This blocks an owner from pointing a profile at an internal host.

A self-hosted gateway on a private network is allowed only when the operator lists its address or prefix in `CALLHARBOR_AI_PRIVATE_NETWORKS` (see [configuration.md](configuration.md#ai-endpoints)). That setting is an admin decision made at deployment time, not something a profile owner can change.

## What the API will never do

- No endpoint returns a stored secret value. `GET /api/secrets` returns metadata only (id, name, purpose, timestamps).
- Secrets are created with `POST /api/secrets` and require the session CSRF token. That route accepts only the telephony purposes and `ai_api_key`. A `chatgpt_credentials` purpose is refused, so a ChatGPT sign-in can only be created through the ChatGPT connection routes.
- AI profile headers are not encrypted. Their values are write-only: reads return only the header names. Keep credentials out of them.
- AI provider key values are never returned. Validation reports fixed reason codes and never provider error text.
- Users can only see and use their own secrets. Another user's secret id returns not-found.
- Telephony profile keys are stored as secrets with the purposes `telnyx_api_key` and `telnyx_webhook_public_key`. They are sealed like any other secret, and they are never returned by the telephony API.

## Verifying the setup

After starting the server with a key, check the secret API from the web UI or with an authenticated session, create a test secret, and confirm it appears in the list without its value.
