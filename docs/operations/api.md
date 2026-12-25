# REST API v1

CallHarbor serves a versioned REST API under `/api/v1`. The machine-readable contract is `api/openapi.json` (OpenAPI 3.1). The tests in `internal/api` fail if the document and the mounted routes disagree.

## Authentication

Every route requires a signed-in browser session cookie, `callharbor_session`. Identity comes only from that session. No route accepts a user or owner identifier, and a request cannot choose another user's data. Anonymous requests receive `401 unauthenticated`.

MCP and OAuth tokens are not accepted on `/api/v1`. The MCP endpoint has its own contract; see `oauth-mcp.md`.

## Routes

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/v1/profiles` | The caller's AI and telephony profiles, without secrets |
| `GET` | `/api/v1/calls` | The caller's calls, newest first, one page at a time |
| `POST` | `/api/v1/calls` | Queue one outbound call; returns `202` (requires `Idempotency-Key`). See [Placing calls](#placing-calls) |
| `GET` | `/api/v1/calls/{call_id}` | One call owned by the caller |
| `GET` | `/api/v1/calls/{call_id}/brief` | The call's stored brief, or `available: false` once purged (see [Call brief and events](#call-brief-and-events)) |
| `GET` | `/api/v1/calls/{call_id}/events` | One page of the call's sanitized event timeline (see [Call brief and events](#call-brief-and-events)) |
| `GET` | `/api/v1/call-stats` | The caller's call counts, connected calls, task outcomes and cost (see [Call statistics](#call-statistics)) |
| `POST` | `/api/v1/calls/{call_id}/hangup` | End a call the caller owns, or any call for an administrator; returns `200` with the current state (see [Ending calls](#ending-calls)) |
| `GET` | `/api/v1/call-policy` | The caller's effective call policy (see [Call policy](#call-policy)) |
| `GET` | `/api/v1/users/{user_id}/call-policy` | A user's stored overrides and effective policy (admin) |
| `PUT` | `/api/v1/users/{user_id}/call-policy` | Set a user's overrides, which can only tighten the installation policy (admin) |
| `GET` | `/api/v1/admin/call-policy-defaults` | The global call guardrail defaults, the installation policy that caps them, and when and by whom they changed (admin). See [Call policy defaults](#call-policy-defaults) |
| `PUT` | `/api/v1/admin/call-policy-defaults` | Replace the global defaults; strict JSON, CSRF, audited in the same transaction (admin). See [Call policy defaults](#call-policy-defaults) |
| `POST` | `/api/v1/users/{user_id}/sessions/revoke` | End a user's live web sessions and OAuth connections; refuses the caller's own id (admin, CSRF). See [User sessions and connections](#user-sessions-and-connections) |
| `GET` | `/api/v1/audit-events` | One page of the audit log, newest first, with filters (admin). See [Audit log](#audit-log) |
| `GET` | `/api/v1/admin/users/{user_id}/calls` | One page of a user's calls, read by an administrator with a stated reason (admin). See [Administrator content access](#administrator-content-access) |
| `GET` | `/api/v1/admin/calls/{call_id}` | One call, read by an administrator with a stated reason (admin). See [Administrator content access](#administrator-content-access) |
| `GET` | `/api/v1/admin/calls/{call_id}/brief` | A call's brief, read by an administrator with a stated reason (admin). See [Administrator content access](#administrator-content-access) |
| `GET` | `/api/v1/admin/calls/{call_id}/events` | One page of a call's event timeline, read by an administrator with a stated reason (admin). See [Administrator content access](#administrator-content-access) |
| `GET` | `/api/v1/admin/calls/{call_id}/transcript` | One page of a call's transcript, read by an administrator with a stated reason (admin). See [Administrator content access](#administrator-content-access) |
| `GET` | `/api/v1/admin/calls/{call_id}/recording` | A call's recording metadata, read by an administrator with a stated reason (admin). See [Administrator content access](#administrator-content-access) |
| `GET` | `/api/v1/admin/calls/{call_id}/recording/audio` | A call's recording audio, read by an administrator with a stated reason (admin). See [Administrator content access](#administrator-content-access) |
| `GET` | `/api/v1/telephony-profiles` | Telephony profiles the caller owns or was granted |
| `POST` | `/api/v1/telephony-profiles` | Create a telephony profile (owner) |
| `GET` | `/api/v1/telephony-profiles/{profile_id}` | One usable telephony profile |
| `PUT` | `/api/v1/telephony-profiles/{profile_id}` | Replace a profile's fields and secrets (owner) |
| `DELETE` | `/api/v1/telephony-profiles/{profile_id}` | Delete a profile not referenced by calls (owner) |
| `POST` | `/api/v1/telephony-profiles/{profile_id}/validate` | Read-only connectivity check (owner) |
| `GET` | `/api/v1/telephony-profiles/{profile_id}/grants` | List grants on a profile (admin owner) |
| `PUT` | `/api/v1/telephony-profiles/{profile_id}/grants/{user_id}` | Grant a user use of a profile (admin owner) |
| `DELETE` | `/api/v1/telephony-profiles/{profile_id}/grants/{user_id}` | Revoke a grant (admin owner) |
| `GET` | `/api/v1/ai-profiles` | The caller's AI voice profiles (see [AI profiles](#ai-profiles)) |
| `POST` | `/api/v1/ai-profiles` | Create an AI profile; the first one becomes the default |
| `GET` | `/api/v1/ai-profiles/{profile_id}` | One AI profile the caller owns |
| `PUT` | `/api/v1/ai-profiles/{profile_id}` | Replace an AI profile's fields; resets connectivity to `unknown` |
| `DELETE` | `/api/v1/ai-profiles/{profile_id}` | Delete an AI profile no call references |
| `PUT` | `/api/v1/ai-profiles/{profile_id}/default` | Make this AI profile the default |
| `POST` | `/api/v1/ai-profiles/{profile_id}/validate` | Read-only connectivity check of an AI profile |
| `GET` | `/api/v1/ai-profiles/{profile_id}/grants` | List grants on an AI profile (admin owner) |
| `PUT` | `/api/v1/ai-profiles/{profile_id}/grants/{user_id}` | Grant a user use of an AI profile (admin owner) |
| `DELETE` | `/api/v1/ai-profiles/{profile_id}/grants/{user_id}` | Revoke an AI profile grant (admin owner) |
| `GET` | `/api/v1/chatgpt-connection` | The caller's ChatGPT connection status (see [ChatGPT account](#chatgpt-account)) |
| `POST` | `/api/v1/chatgpt-connection/authorize` | Start a ChatGPT sign-in. Returns the authorization URL |
| `POST` | `/api/v1/chatgpt-connection/callback` | Finish a sign-in with the pasted callback address `{"callback_url": string}` |
| `DELETE` | `/api/v1/chatgpt-connection` | Disconnect the caller's ChatGPT account |
| `GET` | `/api/v1/chatgpt-connection/models` | Models the caller's ChatGPT account lists (fresh on each call) |
| `GET` | `/api/v1/admin/ai-profile-default` | Read the installation default AI profile (administrator) |
| `PUT` | `/api/v1/admin/ai-profile-default` | Set or clear the installation default AI profile (administrator) |
| `GET` | `/api/v1/admin/ai-endpoint-policy` | Read who may use private AI endpoints (administrator) |
| `PUT` | `/api/v1/admin/ai-endpoint-policy` | Set who may use private AI endpoints (administrator) |
| `GET` | `/api/v1/storage` | Storage usage, recording rows by status, retention policy and last sweep (admin) |
| `GET` | `/api/v1/admin/diagnostics` | Installation diagnostics: version, uptime, schema, feature flags, counts, 24-hour failures and profile connectivity (admin). See [Diagnostics](#diagnostics) |

Only these operations are implemented. Other methods on these paths are not routed. The recording endpoints are described in [Call recordings](#call-recordings) below.

Planned operations are listed in `api/openapi.json` with `x-callharbor-availability: planned`. They are never mounted as operations. Their responses are never a success and never start anything:

- A planned `GET` path, if one is declared, is answered by the API itself. A request needs a valid session, as every `/api/v1` path does. Anonymous requests get `401 unauthenticated`. A signed-in request gets `404` with the `not_found` envelope, `{"error":{"code":"not_found",...}}`. It never reaches the web UI, so the answer is the same whether or not the UI is built. No planned REST route is declared at present.
- A planned `POST` path returns `405 Method Not Allowed` from the router, plain text and not the JSON envelope. Because the web UI's `GET /` pattern matches every path, the router reports a wrong method as 405 rather than 404. For example, `POST /api/v1/calls/{call_id}/transcript` returns `405`, because that path is mounted for `GET` only.

The planned `GET` list is derived from `PlannedRoutes` in `internal/api/v1.go`. `PlannedRoutes` is empty today, so no planned REST route is probed. `internal/api/planned_test.go` checks the mechanism with synthetic planned routes, and `internal/api/openapi_test.go` checks that `PlannedRoutes` matches the operations the OpenAPI document marks planned.

## Call recordings

A call's recording is a two-channel 16-bit PCM WAV at the leg's sample rate. Channel 0 is the remote party and channel 1 is the agent audio that was played. The file is stored encrypted and decrypted only for an authorized read; see `docs/security/recording-encryption.md`.

- `GET /api/v1/calls/{call_id}/recording` returns the recording metadata (`RecordingMetadata` in the OpenAPI document). It never returns audio and never returns a storage path. The MCP tool `get_recording` returns the same fields.
- `GET /api/v1/calls/{call_id}/recording/audio` returns the WAV audio.

Both need a session and are owner-scoped. A call owned by another user, and a call that does not exist, both return `404` `not_found` with the same body (`call not found`). A call with no servable recording returns `404` `not_found` with the body `recording not available`. That covers no recording row, a `failed` or `deleted` recording, and a finalized recording with no audio. Owners who have not opted in get the same response.

**Status codes for the audio endpoint**

- `200`: the full WAV. The body is a 44-byte header followed by the PCM.
- `206`: one byte range, when a single-range `Range` header is sent. The response carries `Content-Range`. Multi-range requests are answered as `multipart/byteranges`, as Go's `http.ServeContent` does.
- `416`: the range is not satisfiable. The response carries `Content-Range: bytes */<size>`.
- `409` `conflict`: the recording is still in progress (`status` is `recording`). Metadata still returns `200` with `status: recording`.
- `401`, `404` as above.
- `503` `unavailable`: recordings are not available. The recording service is not configured on this server, so the audio cannot be decrypted or served.
- `500` `internal`: the audit write failed, or the file could not be read.

**Headers on the audio response.** `Content-Type: audio/wav`, `Cache-Control: private, no-store`, `X-Content-Type-Options: nosniff`, `Accept-Ranges: bytes`. `Content-Length` is set by the standard library from the audio size. By default `Content-Disposition` is `inline`. With `?download=1` it is `attachment; filename="call-<id>.wav"`, where the call id is sanitized to letters, digits, `-` and `_`.

**Mid-stream failure.** Audio is decrypted segment by segment. If a segment fails authentication after the response has started, the server aborts the connection. The client receives a truncated body and no error status. The server logs the cause without the audio. A client must check the byte count against `Content-Length` and not treat a short body as complete.

**Audit.** Every metadata read and every audio read writes an audit event: `recording.read` for metadata and `recording.audio_read` for audio. Denied and refused reads are audited too, with `outcome` set to `denied`. The audit detail records a `reason` code and, for audio reads, the `Range` header truncated to 64 characters. It never records file paths or audio. An audit write failure fails the request with `500` and the standard JSON `internal` error envelope.

**Recording flags.** `quality_flags` lists what degraded the recording. The vocabulary is `caller_gap_filled`, `caller_frames_dropped`, `agent_playout_estimated`, `agent_interrupted`, `agent_playout_unconfirmed`, `write_failed`, `backpressure`, `recovered_after_restart`, `recording_damaged`, `agent_overlap_dropped` and `stream_reconnected_not_recorded`. `recording_damaged` means the file was damaged after its first segment on restart, so the audio ends where the damage starts. `agent_playout_estimated` is set on every recording, because agent timing comes from a model of the playout queue. `agent_overlap_dropped` means agent audio that overlapped audio already written was not recorded. `stream_reconnected_not_recorded` means the call's media stream reconnected after its recording was finalized, so the reconnected audio is not in the file and the status is `partial`.

**Recording setup failure.** A recording that cannot start does not refuse the call. The call runs without a recording: the failure is logged, the media is not tapped, and the row is finalized `failed` when it was already inserted. A reconnect of a call whose recording is still in progress marks nothing; the startup sweep settles that row.

**Preference endpoints.** The owner controls recording with `GET` and `PUT /api/preferences/recording`. These are session-authenticated and self-only. `PUT` requires the CSRF header. The body is strict JSON, `{"enabled": bool, "acknowledged": bool}`, and unknown fields are refused with `400`. Turning recording on needs `acknowledged: true`, or the request gets `400` `invalid_input`. Turning it off never needs an acknowledgement. The response is `{"enabled", "acknowledged_at", "retention_days"}`. Each change writes a `recording.preference_changed` audit event whose detail holds only `from_enabled` and `to_enabled`. An administrator cannot change another user's recording setting: the admin user update refuses the recording fields.

In the recording preference response, `retention_days` is the effective recording retention: the owner's stored value clamped to the installation maximum.

**Retention endpoints.** `GET` and `PUT /api/preferences/retention` control the owner's recording and transcript windows. `PUT` takes both fields, `{"recording_retention_days", "transcript_retention_days"}`, each from 1 to the installation maximum. The response reports the stored values, the effective values and the maximums. They are session-authenticated and self-only, and `PUT` requires the CSRF header. Retention never changes the recording opt-in. See [retention.md](retention.md#preference-api).

These preference paths are not part of the OpenAPI document.

## Storage usage

`GET /api/v1/storage` is administrator-only. It returns:

- `database_bytes`: the database file plus its `-wal` and `-shm` files.
- `recordings_bytes` and `recording_files`: the size and count of regular files under the recordings tree.
- `recordings_by_status`: recording rows counted for each of `recording`, `complete`, `partial`, `failed` and `deleted`.
- `retention_policy`: the defaults and maximums, `audit_retention_days`, `backup_retention_days` and `sweep_interval_seconds`.
- `last_sweep`: the last retention pass, with its finish time and counts only, or `null` before the first pass has finished.

A non-administrator gets `403`, and an anonymous request gets `401`. The response never includes a filesystem path. The schema is `StorageUsage` in `api/openapi.json`. See [retention.md](retention.md).

## Diagnostics

`GET /api/v1/admin/diagnostics` is administrator-only. It reports the state of the installation, from real data, in one read:

- `version`, `started_at` and `uptime_seconds`: the build version and when this process started.
- `schema_version`: the newest applied migration.
- `calls_enabled`, `master_key_loaded` and `oidc_provider_count`: the feature flags in effect.
- `ai_private_networks`: the private AI endpoint prefixes the operator configured.
- `users`: `total`, `active` and `admins_active`.
- `calls`: `by_status` for every call state (zero when none), `active` (calls not yet ended or failed), and `last_24h` with `total`, `failed` and `failure_reasons`. The reasons are the top ten by count, for failed calls created in the last 24 hours.
- `telephony_profiles` and `ai_profiles`: profile counts by their last connectivity check, `verified`, `failed` and `unknown`.
- `storage`: `database_bytes` and `recordings_bytes`, measured the same way as [Storage usage](#storage-usage).
- `retention.last_sweep`: the last retention pass, or `null` before the first one finishes.

The body holds counts, versions and states only. It never includes a secret, a credential, call content, a phone number or a filesystem path.

A non-administrator gets `403`, and the refusal is audited as a `denied` `diagnostics.read` row. An anonymous request gets `401`. A successful read is not audited. The schema is `Diagnostics` in `api/openapi.json`.

## Call transcripts

`GET /api/v1/calls/{call_id}/transcript` returns one page of a call's transcript. It is also available as the MCP tool `get_transcript`, with the same fields.

- **Ownership.** Only the call's owner can read it. A call owned by another user, or a missing call, returns `404 not_found` with the same message, and no turn text.
- **Pages.** A page holds up to 100 turns in `seq` order. Pass `next_cursor` back as `?cursor=` for the next page. `next_cursor` is an opaque string, empty on the last page. A cursor longer than 512 bytes, or one that does not decode, returns `400 invalid_input`.
- **Turns.** Each turn is the latest revision of one `seq`. A later `revision` replaces an earlier one and never edits it. `speaker` is `assistant`, `callee` or `system`. `finality` is `partial` or `final`. `started_ms` and `ended_ms` are millisecond offsets on the timeline named by `timing_source`. `ended_ms` is `null` when unknown.
- **Provenance.** `fidelity` says how far the text matches what was heard and played: `played`, `interrupted_text_includes_unplayed` (the text includes audio that was generated but cut off before it played), `playout_unconfirmed`, `not_played`, `provider_asr_approximate` (approximate text from the provider's recognition or, on `realtime_ws`, from the voice model's out-of-band transcription, flagged `caller_text_model_derived`; not an exact record) or `unavailable`. `timing_source` is `provider` (the voice provider's session timeline) or `local_receive` (when CallHarbor received the event). `generated_ms` and `played_ms` are `null` when unknown. `played_is_estimate` is `true` when `played_ms` is inferred rather than confirmed. Provider identifiers appear as `correlation_id`, `provider_item_id` and `source_ids`.
- **Page flags.** `quality_flags` on the page merges the call's stored flags with two derived ones: `transcript_in_progress` while the media run is open, and `no_media_session` when the call never reached a media run. `finalized` is `true` once the run has ended. The flags are open-ended strings, so clients must accept values they do not know. The documented vocabulary is `caller_transcript_unavailable`, `transcript_in_progress`, `transcript_not_finalized`, `no_media_session`, `two_party_incomplete`, `agent_text_includes_unplayed`, `agent_text_not_played`, `playout_unconfirmed`, `playout_attribution_local`, `playout_updated`, `events_dropped`, `text_truncated`, `turns_grouped_locally`, `timing_local_receive`, `provider_turn_incomplete`, `provider_id_invalid`, `out_of_order_fragments`, `agent_transcript_missing`, `unexpected_caller_transcription_ignored`, `corrected`, `caller_transcript_pending`, `caller_text_model_derived`, `caller_transcript_failed`, `caller_transcript_unresolved`, `caller_text_empty`. Caller flags for `realtime_ws` out-of-band text: `caller_transcript_pending` marks a caller turn whose transcription has not resolved yet and is never shown as complete. `caller_text_model_derived` marks caller text produced by the configured voice model, which is approximate. `caller_transcript_failed` marks a caller turn whose transcription failed, was rejected, timed out or was cancelled. `caller_transcript_unresolved` marks a caller turn still pending when the call ended. `caller_text_empty` marks a successful transcription with no text. The `caller_transcript_unavailable` flag is no longer set for `realtime_ws`. Meanings: `playout_attribution_local` marks every Live agent turn. Live agent audio has no item ID, so its utterance grouping uses the local caller-speech edges, and playout is attributed to it locally. Live agent text is grouped by local utterance, with one provider-timeline exception: a timed delta joins the previous utterance's turn (`correlation_id` `utterance:N-1`) when a caller fragment shows it is late, and only one step back. The rule is detailed in `docs/protocol/FEASIBILITY.md`. `playout_updated` means playout evidence changed after the final text, without the text changing. `provider_id_invalid` means an oversized provider identifier was dropped, not stored, and not remembered for replay. The protocol adapters already end the session with a protocol error on any provider id over 128 bytes, so this flag is a backstop. `transcript_not_finalized` means the call ended without a finalized transcript summary. `corrected` means the final text changed after a final revision had been written.
- **Provider events.** The call timeline keeps each provider event as its type, provider event, item and response IDs, correlation, and safe scalar diagnostics (for example status, usage and error code), per `.agents/ARCHITECTURE.md` ("retain raw provider IDs and diagnostic metadata separately"). Verbatim raw provider payloads are deliberately not stored: transcript text lives in the transcript turns and audio lives in the recording. This is a stated limitation, not raw-event storage. Transcript text is stored in SQLite without app-level encryption; this is inherited, and secrets use AES-GCM via `internal/secrets`.
- **Two-party transcript.** On `realtime_ws`, the caller's (`callee`) text is requested through an out-of-band response from the same configured voice model for each caller audio item. It is model-derived and approximate, with local receive timing, and it is flagged `caller_text_model_derived` and `timing_local_receive`. It is not a dedicated ASR or transcription service, and it is never labelled verbatim. This path is verified only against CallHarbor's independent emulators. Whether the real endpoint accepts these responses, and what extra quota they use, is unverified (open risk R18 in `docs/protocol/FEASIBILITY.md`). Optional external validation may check it, and such a check may incur provider charges.

Failure handling:
- **Rejected.** The endpoint answers with an `error` that names the request's event id. The caller turn is `caller_transcript_failed` with `out_of_band_rejected:<code>`. An `invalid_request_error` also marks the endpoint unsupported, so later caller items fail `out_of_band_unsupported` with no request sent. A rate limit or server error fails only its item when it names the request's event id. An error that names a CallHarbor out-of-band event id (`ch_oob_` requests or `ch_oob_cancel_` cancels) is never a call error, even when its request has already finished; it is dropped.
- **Ignored.** The response carries the purpose echo but a non-null `conversation_id`, so the endpoint did not honour `conversation: "none"`. The item fails `conversation_not_none` and the endpoint is unsupported. Audio from the response fails the item `modalities_ignored`, and CallHarbor cancels that response only. A response with more than 32 text parts fails the item `output_parts_limit` and keeps the text already streamed. A response whose caller text exceeds 32 KiB fails the item `output_text_limit`. The text is measured per part as the larger of the part's streamed deltas and its `output_text.done` text, summed over the parts; a completed `response.done` output used as the final is measured too. The over-limit delta is not forwarded, and the text already streamed is kept.
- **Unresolved.** Caller text is provisional until the request's own `response.done` completes. A request with no terminal event after 30 s fails `timeout` when the next server message is read, even if its text already streamed. It becomes `caller_transcript_unresolved` at close. A caller turn still pending at close is `caller_transcript_unresolved`.
- **Not attributable.** An `error` with no `error.event_id` is attributed to the only pending request only when no other request is pending, that request has no response id yet, and `error.param` is empty or starts with `response`. Any other such error is an ordinary call error. A heuristic-attributed error fails only its item and never latches the endpoint, whatever its type.

Every failure keeps the transcript incomplete (`two_party_incomplete`). A caller turn with partial text and no final is not complete, even when it has text.

**Empty output.** A response that completes with no speech and no text is a successful empty transcription (`caller_text_empty`). This does not make the transcript incomplete by itself. `recording.Complete` accepts an empty caller entry, and the prompt asks for no output when there is no speech. A response with non-text output and no text part is `missing_text`, a failure.

**Timing bound.** Writes made for out-of-band requests and cancels use a 5 s deadline, detached from the read context so a frame is never cut mid-write. The timeout check runs when a server message is read; a silent socket is not woken by a timer.

Do not treat a transcript from this path as a complete record of both parties unless the page carries no `two_party_incomplete` flag.
- **Audit.** Every read that returns a page, and every refused read of a foreign or missing call, writes a `transcript.read` event to the audit log. The event records the actor and the call. A read whose audit write fails returns `500 internal` and no transcript.

## Call brief and events

`GET /api/v1/calls/{call_id}/brief` returns the instructions a call was placed with. Its JSON is `{"call_id", "available", "version", "sha256", "brief"}`. `brief` is `{"recipient", "language", "objective", "context", "instructions", "constraints", "fallbacks", "success_criteria"}`. Every field is present: an absent text field is `""` and an absent list is `[]`. No field is truncated. `sha256` is the digest of the stored canonical brief.

- **Purged brief.** The call exists but its brief was purged by retention. The response is `200` with `available: false` and `version`, `sha256` and `brief` all `null`.
- **Ownership.** A call owned by another user and a missing call both return `404 not_found` with the same body.

`GET /api/v1/calls/{call_id}/events?cursor=` returns one page of the call's timeline, in `seq` order, up to 100 events. The page is `{"call_id", "events", "next_cursor"}`. Each event is `{"seq", "kind", "state", "reason_code", "provider", "correlation_id", "occurred_at", "detail"}`, where the nullable fields are `null` when unknown.

- **Detail.** `detail` is an allowlist of non-content scalars: `code`, `reason`, `status`, `audible`, `played_ms`, `sent_ms`, `caused_by`, `turn_seq`, `quality_flags` and `invalid`. Values are dropped, never truncated, when they break their bound:
  - `code`, `reason` and `status` are provider tokens. They keep only letters, digits, `_`, `.` and `-`, up to 128 characters. Free text with spaces, quotes or other punctuation is dropped.
  - `caused_by` is either a local caller turn, `caller_turn:N` with `N` a positive number, or the fixed value `provider_speech_start`, which stands for a barge-in triggered by the provider's speech start. Provider event ids are never returned, in any field.
  - Flags are at most 64 characters, and at most 20 flags are kept.

  Keys outside the allowlist, nested objects and transcript text never appear.
- **Assessments.** For `assessment.reported`, `detail` holds only `invalid`. The report's canonical payload is never returned.
- **Never returned.** `payload_json` and `provider_event_id` are not exposed.
- **Cursor.** `next_cursor` is opaque and empty on the last page. A transcript cursor, a malformed cursor or one over 512 bytes returns `400 invalid_input`.
- **Ownership.** As for the brief: a foreign or missing call returns the same `404 not_found`.

**Audit.** Every read writes one audit event: `call.brief_read` for the brief and `call.events_read` for the timeline. Success is recorded with `outcome` `success`, and a refused foreign or missing call with `denied` and the detail `{"reason":"not_found"}`. A failed audit write returns `500 internal` and no content.

## AI profiles

AI profiles are served under `/api/v1/ai-profiles`, as listed in the route table above. They use the browser session, and mutations also need the `X-CSRF-Token` header. Another user's profile returns `404 not_found`, the same as a missing one.

- **Error envelope.** A handled error is `{"error":{"code","message"}}`. The `code` is one of the documented `ErrorCode` values. The `message` is a fixed English string for each case and never echoes input, provider text or a secret. A wrong method on a mounted path gets the router's plain-text `405` instead, with no envelope. Codes used on these routes: `unauthenticated` (401), `forbidden` (403, a missing or wrong CSRF token), `not_found` (404), `invalid_input` (400, including a non-JSON content type, invalid JSON and unknown fields), `conflict` (409, a name clash, a profile in use, or a stale validation), `rate_limited` (429), `unavailable` (503, the master key is missing or validation is disabled), and `internal` (500).
- **Deprecated alias.** `/api/ai-profiles` (and `/api/ai-profiles/{id}` and its `/default` and `/validate` subpaths) is the same handler on the older internal path. It is deprecated. The web UI does not use it; the UI calls `/api/v1/ai-profiles`. Its error codes use the same vocabulary as `/api/v1`. Previously it returned `in_use`, `invalid_json`, `secrets_unavailable`, `validation_unavailable` and `csrf_invalid`; those codes no longer appear. Clients should read `error.code` from the list above and use `error.message` for display.
- **Ids.** The server generates `id` as `ai_` plus 22 base64url characters. A request that sends `id` is refused with `400 invalid_input`.
- **Concurrency.** `updated_at` is the stored revision. A validation that finishes after the profile changed returns `409 conflict` and does not overwrite the newer edit.
- **Validation limits.** One validation runs per owner at a time, and eight run across the installation. A refused validation returns `429 rate_limited`.

The profile fields, key and header rules, reason codes and the private-network setting are in [ai-profiles.md](ai-profiles.md).

## ChatGPT account

These routes use the browser session. Each mutation also needs the `X-CSRF-Token` header. They act only on the caller's own ChatGPT connection, and handled errors use the same error envelope as the AI profile routes. The sign-in flow, reconnect and disconnect rules are in [ai-profiles.md](ai-profiles.md#chatgpt-account-sign-in-with-chatgpt).

- **`GET /api/v1/chatgpt-connection`** returns `status` (`not_connected`, `connected`, `reauth_required`, `plan_usage_disabled` or `disconnected`), `email`, `connected_at`, `access_expires_at` and `plan_usage_enabled`.
- **`POST .../authorize`** takes `{}` and returns `201` with `authorization_url`, `redirect_uri` and `expires_at`. The redirect is `http://127.0.0.1:1455/auth/callback`. It returns `429 rate_limited` when five sign-ins are already waiting for the owner.
- **`POST .../callback`** takes `{"callback_url": "..."}`, the full address the browser showed after approval. It returns `200` with the connection. A malformed or mismatched address, an unknown, expired or used sign-in, `access_denied`, or an invalid token returns `400 invalid_input` with the fixed message "The pasted ChatGPT link is not valid for this sign-in. Start again and paste the full link from the browser." A different ChatGPT account returns `409 conflict` with "This is a different ChatGPT account. Disconnect first to switch accounts." After a disconnect, the next sign-in may complete with any account. A provider that cannot be reached returns `503 unavailable` with "ChatGPT could not be reached. Try again shortly." A provider that rejects this server's client returns `503 unavailable` with "ChatGPT sign-in is not configured correctly on this server." When the server cannot store credentials (for example, no master key), it returns `503 unavailable` with "CallHarbor cannot store credentials right now. Check the server's master key configuration." Any failure after the sign-in is consumed requires a new sign-in.
- **`DELETE /api/v1/chatgpt-connection`** returns `200` with `connection` and `remote_revocation` (`confirmed`, `unconfirmed` or `not_needed`).
- **`GET .../models`** returns `200` with `models` (each `id` and `display_name`), `fetched_at` and `voice_capability: "unverified"`. It returns `409 conflict` when the owner is not connected or must sign in again. A provider refusal on this list moves the saved sign-in to `reauth_required` in the same step, so the status never shows connected with a dead token. It returns `503 unavailable` when the provider fails, or when the provider rejects this server's ChatGPT client (fixed message: "ChatGPT sign-in is not configured correctly on this server.").

Errors use the fixed messages listed above. They never include provider text, input echoes or tokens. Each action writes one audit row: `chatgpt_connection.authorize` when a sign-in starts, `chatgpt_connection.connect` when it finishes (outcome `success`, or `failed` with a fixed reason such as `invalid_callback`), and `chatgpt_connection.disconnect` with `remote_revocation` in its detail.

The sign-in routes are documented in the OpenAPI file under `/api/v1/chatgpt-connection`. The `credential_source` and `model_source` fields are part of the AI profile body, described in [AI profiles](ai-profiles.md#fields).

`get_profiles` (REST `GET /api/v1/profiles` and the MCP tool) includes each AI profile's `is_default`, `connectivity_status` and `connectivity_reason`. These fields were added without removing any existing field.

## Telephony profiles

Every telephony route needs a valid session. Each write also needs the session's CSRF token in the `X-CSRF-Token` header; a missing or wrong token returns `403 forbidden`.

- **Secrets are write-only.** `api_key` and the optional `webhook_public_key` are accepted on create and replace. No response, log line or error contains them. On replace, an omitted `api_key` keeps the stored key. On replace, an omitted or empty `webhook_public_key` keeps the stored key, and JSON `null` removes it. `null` is refused on create.
- **Connection application.** `connection_id` is required on create and replace, at most 128 bytes. Calls dial through this Call Control application, so a profile without one cannot place a call. A profile saved before this field became required has no `connection_id`, and its validation fails with `application_not_found` until it is replaced. The owner sees `connection_id`. A granted user does not.
- **Request bodies are one JSON value.** Anything after the value, including a second value or a stray bracket, returns `400 invalid_input`.
- **Access.** A profile is visible to its owner and to users it was granted to. Anyone else gets `404`, so the existence of another user's profile is not revealed.
- **Grants are admin-only.** Only an admin who owns the profile may list, grant or revoke. A non-admin gets `403` on every grant route, including the owner's.
- **Validation** checks the stored key, the Call Control application named by `connection_id` (always checked, since `connection_id` is required) and the caller number. It sends GET requests only and never places a call. The application must have `webhook_api_version` `"2"`; any other value fails with `webhook_api_version_unsupported` (see [calls-telnyx.md](calls-telnyx.md#5-validate-the-profile)). The result is stored as `connectivity_status` (`verified` or `failed`) with a fixed `connectivity_reason` code. The reason codes are `invalid_credentials`, `application_not_found`, `application_inactive`, `webhook_api_version_unsupported`, `number_not_found`, `number_inactive`, `number_not_on_application`, `provider_unreachable` and `secrets_unavailable`. Provider text is never returned.
- **Changes reset validation.** Updating any field sets `connectivity_status` back to `unknown`. A validation that finishes after the profile was changed is refused with `409 conflict` (`telephony profile changed during validation`) and does not overwrite the stored result. The audit log records the attempt as `failed` with the detail `changed_during_validation`. Validate again.
- **Deletes** are refused with `409 conflict` while calls reference the profile.
- **Secrets unavailable.** When the master key is not configured, a create or replace that needs to store a secret returns `503` with the envelope code `internal`, because the shared code set has no unavailable code. The OpenAPI document lists this `503` response on both operations. Nothing is persisted on that path.
- **Update schema.** `PUT` uses `TelephonyProfileUpdate`, in which `api_key` is optional. `POST` uses `TelephonyProfileWrite`, in which `api_key` is required.

## Listing calls

`GET /api/v1/calls` uses keyset pagination over `(created_at DESC, id DESC)`.

- `limit`: integer from 1 to 100. Defaults to 50. `0`, values above 100, and non-integers return `invalid_input`.
- `cursor`: the opaque `next_cursor` from the previous page. A missing or empty cursor means the first page. A malformed or tampered cursor returns `invalid_input`. A cursor longer than 512 bytes returns `invalid_input` and is never decoded or sent to the database. An empty `next_cursor` means the last page.
- A cursor timestamp with a non-UTC offset, such as `+02:00`, names the same instant and is normalized to UTC. Sub-millisecond digits are truncated to milliseconds.
- `status`: optional. One of `queued`, `initiating`, `ringing`, `active`, `ending`, `ended`, `failed`. Any other value returns `invalid_input`.
- `outcome`: optional. One of `success`, `partial`, `failed`, `unknown`, or `pending`. `pending` matches calls whose `task_outcome` is not yet recorded (`null`). Any other value returns `invalid_input`.
- `q`: optional free-text search over the call's `to_number` and its brief `recipient`. It is trimmed, and more than 100 characters returns `invalid_input`. The match is a case-insensitive literal substring test, so `%` and `_` are ordinary characters. Spaces, dashes and parentheses are also removed from `q` when it is matched against `to_number`, so `+1 415 555` finds `+14155550111`. A `q` that is only separators matches nothing. A call whose brief was removed by a retention purge matches only on `to_number`.

Filters combine with AND, and the keyset cursor stays valid across filtered pages. Only the caller's own calls are searched.

Cursors are opaque and should not be parsed or constructed by clients.

## Call statistics

`GET /api/v1/call-stats` returns aggregates over the caller's own calls. It needs a session and the read scope. It is REST only; no MCP tool exposes it.

- `days`: optional integer from 1 to 3650. When present, only calls created in the last `days` days (measured from the server clock, as `created_at >= now - days`) are counted. A missing value means all time. `0`, negative, out-of-range, empty or non-integer values return `invalid_input`.

The response:

```json
{
  "days": 30,
  "since": "2026-11-01T10:00:00.000Z",
  "total_calls": 12,
  "technical_status": {"queued": 0, "initiating": 0, "ringing": 0, "active": 0, "ending": 0, "ended": 9, "failed": 3},
  "connected_calls": 7,
  "task_outcome": {"success": 4, "partial": 1, "failed": 2, "unknown": 1, "pending": 4},
  "cost": {
    "confirmed": [{"currency": "USD", "amount": "1.25", "calls": 3}],
    "estimated": [{"currency": "USD", "amount": "0.40", "calls": 2}],
    "unavailable_calls": 7
  }
}
```

- `days` and `since` are `null` for an all-time read. `since` is the RFC 3339 UTC window start.
- Every status and outcome key is always present, with a zero count when there are no calls.
- `connected_calls` counts calls with an answered event. It is connected talk, not task success.
- `task_outcome.pending` counts calls with no outcome recorded yet.
- Cost is classified exactly as a call's `details.cost` is: a provider-confirmed success is `confirmed`; otherwise a recorded estimate is `estimated`; otherwise the call counts in `unavailable_calls`. Each currency's amount is a decimal string, and currencies are sorted. Each call is counted in one group only.

## Call view fields

Each call (on `GET /api/v1/calls/{call_id}`, list items, and the MCP tools `get_call` and `list_calls`) also includes:

- `recipient`: the brief's recipient, or `null` when there is no brief (after a retention content purge) or the recipient is empty.
- `answered_at`: the earliest time the callee answered, or `null` when the call was never answered. This is connected time, not task success.
- `duration_seconds`: whole seconds from `answered_at` to `ended_at`, never negative. It is `null` unless both exist. This is connected talk time, not billed time.

## Task outcome

Every call has two separate facts. Neither implies the other.

- `technical_status` says what the telephony and media path did: `queued`,
  `initiating`, `ringing`, `active`, `ending`, `ended` or `failed`. A successful
  dial or a normal hangup reaches `ended` without any claim about the task.
- `task_outcome` says whether the task was achieved: `success`, `partial`,
  `failed` or `unknown`. It is `null` until the outcome is evaluated.

A normal hangup is never `success`. A call that ends `ended` with no evidence of
the task being done is `unknown`, not `success`.

`details.task_assessment` gives the reasoning behind `task_outcome`. It is `null`
until an outcome is recorded, and then it is an object:

- `reason_codes`: ordered, de-duplicated codes (below).
- `evidence`: up to 32 references. Each has `kind` (`transcript_turn` or
  `call_event`), `seq`, and where relevant `criterion` (1-based into the brief's
  success criteria), `met`, `speaker`, `fidelity` or `code`. Evidence is a
  reference, not content: it never carries the callee's words. To read the words
  at a `transcript_turn` `seq`, use the audited
  [transcript endpoint](#call-transcripts), which records a `transcript.read`
  event. The raw `assessment.reported` call event keeps the voice model's evidence quote for the outcome worker only, so no REST or MCP response returns it, `PurgeCall` removes it with the call's other transcript data, and any future transcript-only retention must scrub it as well. For `call_event` evidence `seq` is the call event's own sequence number
  (`call_events.seq`). It is separate from the transcript turn `seq`, and it is
  not exposed as a public read today. `met` is set only on transcript evidence
  that names a criterion. It is omitted for `call_event` evidence and for
  outcome-level quotes.
- `source`: `technical` when no voice-session self-report was used, or
  `voice_session` when the outcome rests on one.
- `assessed_at`: the RFC 3339 UTC time the outcome was recorded. Recording the
  outcome does not change the call's `updated_at`; watch `task_outcome` or
  `task_assessment.assessed_at` to see that it has been recorded.

The same object appears on `GET /api/v1/calls/{call_id}`, on list items, and on
the MCP tools `get_call` and `list_calls`.

### Reason codes

`reason_codes` mixes two vocabularies. The call's technical reason is unchanged
and stays in `details.outcome_reason_code`.

Technical codes name what happened on the call:
`no_answer`, `busy`, `rejected`, `call_failed`, `media_failed`,
`transcript_unavailable`, `transcript_incomplete`, `no_conversation`.

Task codes name why the outcome is what it is:

| Code | Meaning |
|---|---|
| `confirmed` | The callee confirmed the requested outcome. |
| `alternative_accepted` | The callee accepted an alternative. Whether it was within the brief's constraints is the voice model's report (`respected: true`), not verified against the transcript evidence. |
| `partially_fulfilled` | Some criteria were met, not all. |
| `callee_refused` | The callee refused. |
| `callee_unable` | The callee could not help. |
| `voicemail` | The call reached voicemail. |
| `wrong_party` | The callee was not the intended party. |
| `other` | None of the above. |
| `assessment_missing` | No voice-session report was made, or the report's own response did not complete (cancelled, incomplete, failed, or no terminal `response.done`). Its arguments are not evidence. |
| `assessment_unsupported` | The protocol has no model report channel (`live_ws`; see FEASIBILITY R20). |
| `assessment_invalid` | A stored report failed validation and was skipped. |
| `assessment_contradictory` | The report's outcome and reason disagree. For example, a failed or partial outcome with a success reason (`confirmed`, `alternative_accepted`). The result is `unknown`. |
| `assessment_conflicting` | Valid reports for the same call name different outcomes. The result is `unknown`. The latest report does not win. |
| `evidence_unverified` | A quote did not match a final callee turn, was too weak (fewer than 3 words and 12 letters), or was preceded by a negation in the callee's turn. |
| `evidence_missing` | A required criterion has no verified evidence. |
| `evidence_truncated` | Evidence was cut to the 32-item bound. |
| `criteria_unmet` | A success claim has some criteria met but not all. |
| `constraint_violated` | A brief constraint was reported as not respected. |
| `constraint_unreported` | A success omitted a brief constraint. An omitted constraint is not treated as respected. |
| `evaluation_bound_exceeded` | The call's transcript is larger than the evaluation bound. The result is `unknown`, so the call is not retried forever. |
| `evaluation_input_invalid` | The call's stored brief or facts cannot be read. The result is `unknown`, so the call is not retried forever. |

### Evidence semantics

- A quote matches a transcript turn by whole words, after lowercasing, removing
  apostrophes, and turning every other non-letter, non-digit character into a
  space. A match must start
  and end on a word boundary, so `no` never matches inside `not`. This is not a
  substring match. Quotes longer than 500 characters are unverified.
- A quote needs at least 3 words or 12 letters after normalization. A shorter
  quote such as `yes` is unverified, so it can never make an outcome a success.
- Negation applies only to a met quote. A met quote is unverified when:
  - a negating word is among the two words immediately before it, whatever
    punctuation sits between them. So `I'm afraid not, table for two is booked`
    and `Not tonight; table for two is booked` do not verify;
  - or a negating word appears earlier in the same clause, in the same callee
    turn. The negating words are `not`, `never`, `cannot`, `can't`, `won't`,
    `don't`, `isn't`, `unable`, `nobody`, `nothing`, `neither`, `nor`,
    `without`, `unsure`, `not sure` and `whether`. A clause ends at a comma,
    semicolon, colon, sentence punctuation or a dash (`-`, `–`, `—`), but not at
    a full stop after an abbreviation or an initial such as `Dr.` or `p.m.`, and
    not at a hyphen inside a word such as `re-book`. So `we cannot book a table
    for two` does not verify `book a table for two`, and neither does `I don't
    think your table for two is booked yet`, `I am not sure your table for two is
    booked`, `we can't confirm whether your table for two is booked` or `it's
    not true that your table for two is booked`. By contrast `Don't worry, your
    table for two is booked` verifies, because the comma ends the clause;
  - an n't contraction (see below), such as `didn't`, `couldn't`, `wasn't`,
    `wouldn't` or `haven't`, is among the two words immediately before the quote
    or earlier in its clause;
  - the quote itself is negative: it contains a negation word or contraction, or
    `no` followed by a word with no comma or sentence punctuation between them.
    So `could not book a table for two` and `no table for two at eight` never
    verify a met criterion.
- An apostrophe joins the letters on either side into one word, so `can't` is
  `cant`. The apostrophe characters are `'`, `’` (U+2019), `‘` (U+2018), `ʼ`
  (U+02BC), `＇` (U+FF07), the prime `′` (U+2032) and the backtick. A word is
  joined only when a letter follows the apostrophe, so a quoted word such as
  `'agent'` is not negated. A joined word is an n't contraction only when the
  letters after its last apostrophe are exactly `t` and the word ends in `nt`:
  `didn't`, `couldn't` and `haven't` negate, but `l'instant` and `O'Grant` do
  not.
- `no` negates only when it is the word immediately before the quote, with no
  comma or sentence punctuation between them. So `No problem, booked a table for
  two` verifies, and `No table for two` does not.
- A matched span must not cross a sentence end. `!` and `?` always end a
  sentence. A `.` ends one only when it is followed by whitespace and then an
  uppercase letter, or by the end of the text, and the word before it is not a
  single letter, all digits, or one of `mr`, `mrs`, `ms`, `dr`, `st`, `jr`, `sr`,
  `vs`. A `.` between two digits is part of a number. So `8 p.m. tonight`, `8.30`,
  `$12.50` and `Dr. Smith` do not end a sentence, but `We cannot. Book a table`
  and `Lunch is free. Book a table` do.
- The negation scope is a heuristic, not a parser. It fails safe in one
  direction: a negating word in the two-word window or earlier in the clause
  counts, even when it does not negate the quote. A real confirmation can be
  marked unverified this way, but it is never a false success. For example,
  `never mind, book a table for two` does not verify a met criterion. `never` is
  two words before the quote, so the window applies even though a comma sits
  between them. This is the fail-safe over-block, and a reader could take the
  sentence as a confirmation. `Don't worry, your table for two is booked`
  verifies: `Don't` is outside the two-word window, and the comma ends its
  clause. The list of negating words, including `unsure`, `not sure` and
  `whether`, is a judgment call. An uncertain statement is not a confirmation, so
  those words fail safe.
- A quote for an unmet criterion, such as a refusal, is never checked for
  negation. Outcome-level quotes are not checked for negation under a failed
  outcome, because any verified quote supports failure.
- A quote resolves to the earliest final callee turn that fully supports it, by
  the same rule used to verify it. Only final callee turns can support evidence.
  Caller turns and partial turns never do. An unmatched quote stays unverified.
- A final callee turn makes a call answered only when the call's effective reason
  is not `no_answer` or `busy`, or an answered event exists. Carrier early media
  can produce a callee turn for a call that never connected.
- Callee turns are the words the other party spoke. On `realtime_ws` the
  transcript of those words is model-derived and approximate. Verification
  proves provenance only: the quoted words appear in the stored transcript of
  the callee. It does not prove the meaning or the truth of what was said. A
  callee can also say words that instruct the model (prompt injection). Such
  words are still only text. They can be quoted only if they appear in the
  transcript, and they cannot make an outcome a success without the rules above
  holding.
- Verified evidence is kept on `unknown` results too, so a reader can see which
  references were checked. This is a documented design choice. The result stays
  `unknown`, and the evidence does not make it a success.
- A quote for a criterion the session reported not met (`met: false`) is kept as
  evidence, for example a refusal. It never counts toward success or partial.
- Evidence is bounded to 32 items. Excess items add `evidence_truncated`.

### Deciding the outcome

- `success` needs a success reason, every brief constraint reported and
  respected, and every criterion reported met and verified. A brief with no
  criteria needs at least one verified met quote. Quotes may be given at the
  outcome level (`evidence_quotes`) for this.
- `partial` needs at least one verified, met criterion. A partial claim with a
  success reason is `assessment_contradictory`.
- `failed` needs at least one verified quote, on any criterion or at the outcome
  level, such as a refusal or a voicemail greeting. A failed claim with a
  success reason is `assessment_contradictory`.
- Whether each brief constraint was respected is the voice model's report
  (`respected: true`). It is not verified against the transcript evidence. Only
  the criteria are checked against the callee's words.
- An omitted brief constraint in a success is `constraint_unreported`.
- Valid reports that disagree on the outcome are `assessment_conflicting`.

### Voice-session assessment

The outcome is assessed only from the voice session that handled the call. No
other model is used.

- On `realtime_ws` calls the model is offered one tool, `report_task_outcome`.
  It reports `success`, `partial` or `failed`, a closed-set reason, a met or not
  met flag per criterion with the callee's exact words, and a respected or not
  respected flag per constraint. CallHarbor acknowledges each valid report and
  never asks the model to speak in reply.
- On `live_ws` calls no assessment is collected, so the result carries
  `assessment_unsupported` and is `unknown` unless the call was never answered.
- A report that fails validation is stored only as an invalid marker, never its
  raw arguments. It adds `assessment_invalid`. CallHarbor acknowledges an invalid
  report that has a usable call id with the function output
  `{"status":"invalid"}`, so the model's call does not wait. A report with no
  usable call id has nothing to answer and gets no acknowledgement. A usable
  report is acknowledged with `{"status":"recorded"}`. A report with no response
  id is still acknowledged as recorded to the model, as the protocol requires, but
  it is never stored as an assessment.
- The report's criteria and constraints are bounded to 20 items each, the same
  limit as the brief's success criteria and constraints.
- Evidence cites the callee's words only. The stored caller transcript on
  `realtime_ws` calls is model-derived and approximate, so it is never quoted as
  evidence.
- A report is evidence only when its own response's `response.done` completes
  with status `completed`. A report whose response is cancelled, incomplete or
  failed, or never reports done, yields `unknown` with `assessment_missing`.
  This is emulator-verified only.
- Whether the real Realtime endpoint accepts this tool and calls it reliably is
  **unverified** (`docs/protocol/FEASIBILITY.md`, R19). Until that is checked, a
  missing report yields `unknown` with `assessment_missing`, and a failed or
  invalid report yields `unknown` with `assessment_invalid`.

### Timing

A terminal call waits 2 minutes after it ended before its outcome is evaluated,
whether or not it was answered. A call that hung up before its answered signal
arrived can still be completed by a late answered signal within that time. A
transcript that is still unfinished at that point is reported as
`transcript_incomplete`. The outcome is recorded once and is not changed later.

### Upgrade

Migration 0010 adds the task-outcome columns with no value, so every call that
already exists is unassessed. The migration does not backfill outcomes. After
the upgrade, the worker assesses existing terminal calls itself:

- It evaluates them in batches of `BatchSize` calls per tick (16 by default), in
  the same order as new calls, oldest ended first. A large history therefore
  takes several ticks to finish, and each batch runs after dialing.
- A call that never connected (no answer, busy, rejected or another failure) is
  recorded `failed` with a technical reason code, on its call events.
- A call that connected but has no voice-session report is `unknown` with
  `assessment_missing`. This includes a call whose media failed. It is never
  `success` from the upgrade alone.
- Each upgraded call's `assessed_at` is the time the worker recorded it, which is
  the upgrade time, not the time the call ended. The outcome is written once, so
  a rerun changes nothing.
- A call whose transcript is too large or whose stored brief cannot be read is
  recorded `unknown` with `evaluation_bound_exceeded` or
  `evaluation_input_invalid`, so it is not retried forever.

Existing calls therefore show `task_outcome` only after their batch runs. Until
then `task_outcome` and `task_assessment` are `null`.

## User sessions and connections

`POST /api/v1/users/{user_id}/sessions/revoke` is administrator-only and needs the CSRF header. In one transaction it revokes every live web session and every live OAuth grant family of the user, and writes a `user.sessions_revoked` audit row. The response is:

```json
{ "sessions_revoked": 1, "oauth_grants_revoked": 1 }
```

- The audit row records counts only, in `detail`: `{"sessions":n,"oauth_grants":m}`. It never records a token, a session value or a client secret.
- An administrator's own id is `invalid_input`. Sign out to end your own session.
- An unknown user is `not_found`, and nothing changes.
- A non-administrator gets `403` and a `denied` audit row. A bad CSRF token gets `403` with no change.

The administrator user lists also carry two additive integers, on `GET /api/users` and `GET /api/users/{id}`:

- `active_sessions`: web sessions that would still authenticate now. They are not revoked, not past the absolute expiry, and were last seen within the 30-minute idle window.
- `oauth_connections`: OAuth grant families that are not revoked.

Other users see the base view without these fields. The contract is `SessionsRevoked` in `api/openapi.json`.

## Audit log

`GET /api/v1/audit-events` is administrator-only. It returns one page of audit events, newest first, by id:

```json
{ "items": [ { "id": 42, "occurred_at": "2026-11-23T10:00:00Z", "actor_user_id": "root", "actor_username": "root", "actor_role": "admin", "target_user_id": "alice", "target_username": "alice", "action": "user.sessions_revoked", "resource_type": "user", "resource_id": "alice", "outcome": "success", "detail": {"sessions": 1, "oauth_grants": 1} } ], "next_cursor": null }
```

Filters, all optional and combined with AND:

| Parameter | Meaning |
| --- | --- |
| `actor_user_id` | Rows whose actor is this user |
| `target_user_id` | Rows whose target is this user |
| `action` | Exact action name, at most 128 characters |
| `outcome` | `success`, `denied` or `failed` |
| `since`, `until` | Inclusive RFC 3339 instants. `since` must not be after `until` |
| `cursor` | The opaque `next_cursor` from the previous page, at most 512 bytes |
| `limit` | 1 to 100. Defaults to 50 |

`next_cursor` is `null` on the last page. An invalid filter, cursor or limit is `invalid_input`.

Rules that apply to the log:

- A successful administrator read is **not** audited. Reading the log does not add rows to it.
- A refused read is audited as `audit.read` with outcome `denied`, and the caller gets `403`.
- `detail` is the stored JSON parsed as an object. A value that does not parse as an object is returned as `{}`, so one bad row cannot fail a page.
- The writers of `detail_json` hold fixed codes, counts and setting values, and never a secret, token, session value, key, recording path or transcript text. Two details carry caller-supplied text: `admin.content_access` stores the typed `reason` (3 to 200 characters, trimmed), and `recording.audio_read` stores the request's `Range` header, truncated to 64 characters. A reason is therefore never a place for sensitive data.

A refused read or write by a signed-in caller is recorded as a `denied` row under the caller's real role. This includes an administrator's invalid write, where the table says so. Successful reads are not audited.

| Action | Written when |
| --- | --- |
| `ai_endpoint_policy.update` | A change succeeds (`success`). An invalid body or value by an administrator is `denied`, and so is a non-administrator's write |
| `ai_endpoint_policy.read` | A non-administrator's read is refused (`denied`) |
| `ai_profile.installation_default` | A change succeeds (`success`). An invalid body, or an unknown or not-shareable profile, by an administrator is `denied`, and so is a non-administrator's write |
| `ai_profile_default.read` | A non-administrator's read is refused (`denied`) |
| `ai_profile.grant`, `ai_profile.revoke` | A grant or revoke succeeds (`success`), or is refused (`denied`) |
| `ai_profile.grants_list` | A refused grant-list read is `denied`. A successful list is not audited |

The contract is `AuditEventsPage` in `api/openapi.json`. The indexes behind the filters are added by migration `0014_audit_read_indexes`.

## Administrator content access

Administrators can read another user's call content, but only on purpose. The
`/api/v1/admin/...` content routes are GET only and take the same query
parameters, paging, `Range` behavior and response bodies as their owner
endpoints:

- `GET /api/v1/admin/users/{user_id}/calls`: one page of the user's calls.
- `GET /api/v1/admin/calls/{call_id}`: one call.
- `GET /api/v1/admin/calls/{call_id}/brief`, `/events`, `/transcript`,
  `/recording`, and `/recording/audio`: the call's content.

Rules that apply to these routes:

- **No implicit browsing.** An administrator reads one named user or one named
  call. Nothing lists across users.
- **A reason is required.** Every route takes a `reason` query parameter. It is
  trimmed, must be 3 to 200 characters, and must not contain control
  characters. A missing or invalid reason is `400 invalid_input`. Nothing is
  read and no audit row is written.
- **Administrator only.** A session without the administrator role gets
  `403 forbidden` and a `denied` `admin.content_access` audit row. An anonymous
  request gets `401`.
- **An unknown call or user is `404 not_found`.** A `denied` row is written with
  `reason: not_found`. Its target is empty, because the owner is unknown, and the
  id the administrator asked for is in `resource_id`.
- **The access is recorded before the content is read.** On success an
  `admin.content_access` row is written with the administrator as actor, the
  owner as target, the resource type and id, and the detail
  `{"reason":"...","resource":"call|brief|events|transcript|recording|recording_audio|calls"}`.
  If that row cannot be written, the request fails with `500 internal` and no
  content is returned.
- **The read is audited again, as usual.** The content read then writes its
  normal per-resource row (for example `transcript.read`), with the administrator
  as actor, role `admin`, and the owner as target.

The owner endpoints are unchanged. An administrator who calls them for another
user's call still gets `404`, the same as any other user.

Administrator access exists only on the `/api/v1/admin/...` routes, and it is
never a side effect of the administrator role.

**Playback writes one row per request.** A recording plays by sending several
`Range` requests, for example for the first chunk, a seek and the tail. Each
request is a separate read and writes its own `admin.content_access` success
row. Rows are not merged per playback, so use the row count as the number of
reads, not the number of listens.

**The access log omits the reason.** The request log records the matched route
pattern, the status and the duration. It does not record the query string, so
the `reason` is never in the log. A request that matches no route is logged as
`unmatched`. The reason is in the query string, which the request log does not
record. A reverse proxy in front of CallHarbor that logs full URLs would record
it, so configure the proxy to log paths without query strings.

Successful administrator audit-log reads are not audited, as described under
[Audit log](#audit-log). Content access is audited because it is the access
itself.

## Errors

Every error uses one envelope:

```json
{"error": {"code": "not_found", "message": "call not found"}}
```

| Code | HTTP status | Meaning |
| --- | --- | --- |
| `unauthenticated` | 401 | No valid session |
| `forbidden` | 403 | Authenticated but not allowed |
| `insufficient_scope` | 403 | Token scope is too narrow (not used by session routes) |
| `not_found` | 404 | Missing, or owned by another user. The two cases are indistinguishable. |
| `invalid_input` | 400 | Bad query parameter or path value |
| `conflict` | 409 | State conflict, including `idempotency_conflict` and `idempotency_key_expired` |
| `unavailable` | 503 | Calls are not running (see `calls_unavailable` under [Placing calls](#placing-calls)) |
| `internal` | 500 | Unexpected failure. The message is always `internal error`; details go to the server log only. |

## MCP tool errors

The MCP tools use the same codes and the same `{"error":{"code","message"}}` text as this API. There are two kinds of failure:

- **Service errors** come from the shared service layer: `not_found`, `invalid_input`, `insufficient_scope`, `unauthenticated` and `internal`. The tool result has `isError` set and no structured content, and its text is the envelope.
- **Schema rejections** come from the go-sdk before the handler runs. An unknown `status`, a `limit` outside 1 to 100, or a `cursor` over 512 bytes is refused against the tool's JSON schema. The result has `isError` set, but its text names the rule that failed and is not the service envelope. Clients should check `isError` first, and read the envelope only when the text parses as one.

`internal` always carries the message `internal error`. The cause is logged on the server only.

## Idempotency

Commands that create work take an `Idempotency-Key` header. Today that is `POST /api/v1/calls` and the `make_call` MCP tool. The key is 1 to 128 characters, must be valid UTF-8, and may not contain whitespace or non-printable characters. An invalid key is rejected with `invalid_input` before any work starts. The format check is `service.ValidateIdempotencyKey`.

Keys are scoped to the owner. A repeated request with the same key and the same request returns the current call and its original `created_at`, and does not dial again. The same key with a different request is `409 idempotency_conflict`. The comparison covers the telephony profile, the number, `record`, `max_duration_seconds` and the canonical brief. It does not cover the AI profile, which the server selects from the caller's own profiles.

A key is honored while its call row exists. Once retention has purged the call's brief, transcript and events (see [retention](retention.md)), the call row can remain while its recording is kept. A replay of that key then returns `409 idempotency_key_expired`. Start a new call with a new key.

## Placing calls

`POST /api/v1/calls` takes a JSON body with `profile_id`, `to` (E.164), `objective`, and optional `recipient`, `language`, `context`, `instructions`, `constraints`, `fallbacks`, `success_criteria`, `max_duration_seconds` (1 to 7200, default 600) and `record`. Unknown fields are rejected. It needs a session cookie and the CSRF token. The body is capped at 300 KiB.

It returns `202` with `{"call_id", "status": "queued", "created_at"}`. The dial happens later, in the call worker, so a `queued` status is the only status the response can show. Poll `GET /api/v1/calls/{call_id}` for progress.

Refusals and their codes:

| Code | When |
| --- | --- |
| `invalid_input` (400) | Malformed JSON, a missing `Idempotency-Key`, or a field out of range |
| `brief_too_large` (400) | The rendered brief is over `CALLHARBOR_MAX_CALL_BRIEF_BYTES`. The brief is never truncated. The message names the setting. |
| `ai_profile_required` (409) | The caller owns no AI profile |
| `ai_profile_ambiguous` (409) | The caller owns more than one AI profile and has no default. No request field selects one. |
| `not_found` (404) | Unknown or ungranted telephony profile. The response is the same in both cases. |
| `telephony_not_verified`, `telephony_connection_missing`, `telephony_webhook_key_missing` (409) | The telephony profile is not ready. Validate it first. |
| `unavailable` (503), reason `calls_unavailable` | The call worker is not running (see below). No row is written. |
| `forbidden` (403), reason `destination_denied`, `destination_not_allowed` or `cost_limit_exceeded` | The destination is denied or not in the allow list, or the estimate is over the per-call cost limit. No row is written. |
| `invalid_input` (400), reason `max_duration_exceeds_policy` | An explicit `max_duration_seconds` is above the effective policy maximum. No row is written. |
| `conflict` (409), reason `cost_unavailable`, `concurrency_limit` or `global_concurrency_limit` | A cost limit has no estimate rate, or a capacity limit is reached. No row is written. |
| `rate_limited` (429), reason `rate_limited` | The user has placed the maximum calls for the hour. No row is written. |

Each refusal message starts with its reason code, then a colon and a short
explanation. The full list, and the setting behind each, is in the
[calls and Telnyx setup guide](calls-telnyx.md#refusals).

`calls_unavailable` means the server is missing `CALLHARBOR_PUBLIC_URL` or the master key. The worker runs only when both are set, so the server refuses calls instead of queuing them. At startup the log says `calls are disabled until CALLHARBOR_PUBLIC_URL is set` (info) or `calls are disabled: they need the secrets master key` (warning). See the [calls and Telnyx setup guide](calls-telnyx.md).

## Ending calls

`POST /api/v1/calls/{call_id}/hangup` ends a call. It takes no body and needs the
session cookie and the CSRF token. The owner may end their own call, and an
administrator may end any call through this REST route. Any other caller gets
`404 not_found`, and that refusal is audited with outcome `denied` and no owner in
it. A missing CSRF token gets `403 forbidden` and changes nothing.

The response is `200` with `{"call_id", "technical_status", "task_outcome"}`. It
is the state the request leaves the call in. A live call reports `ending` until
Telnyx confirms the hangup. A call that has not been dialed is ended without a
dial. A repeat request returns the current state. For a call still `ending`, it
may send the hangup again, but every send carries the same command id, so Telnyx
receives one distinct command. The MCP tool `hangup_call` does the same for the caller's own calls and
needs the `mcp:call` scope. MCP actors are never administrators.

Only a successful hangup and a cross-owner refusal write a `call.hangup` audit row.
A `404` for a missing call, an invalid `call_id`, a missing scope, and a CSRF
refusal write none. See the [calls reference](calls-reference.md#emergency-hangup).

The web app's call detail view shows call information only and has no hang-up control; end calls through the REST route or MCP.

## Call policy

Each user's effective call policy combines the installation settings with an
administrator's per-user overrides. Overrides can only tighten a limit: the
effective value is the stricter one. `GET /api/v1/call-policy` returns the caller's
own effective policy. The admin routes return both the stored overrides and the
effective result for one user. A write is refused with `invalid_input` when a value
is out of range, and with `forbidden` for a non-admin. Money is a decimal string,
never a float. The installation settings are read at startup, so a change to them
takes effect after a restart. See the [calls reference](calls-reference.md#per-user-policy)
for the setting names.

### Call policy defaults

`GET` and `PUT /api/v1/admin/call-policy-defaults` set global defaults that apply
to every user who has no override of their own. Both routes are administrator
only. `PUT` also needs the CSRF token.

The body is the same strict JSON as the per-user policy: unknown fields are
refused, and a `null` numeric field inherits. A write replaces all of the
defaults. The response is `{"defaults": {...}, "installation": {...},
"updated_at": "...", "updated_by": "..."}`. `installation` shows the environment
policy that caps the defaults, so an administrator can see the ceiling a default
cannot pass.

A refused write is audited as `call_policy_defaults.update` with outcome `denied`.
A refused read by a non-administrator is audited as `call_policy_defaults.read`
with outcome `denied`. A successful write is audited as `call_policy_defaults.update`
with outcome `success`, in the same transaction as the write. Defaults are read on
every call, so a change applies to the next call without a restart. The precedence
is described in [admin.md](admin.md#call-policy-precedence).

## Response conventions

- Timestamps are UTC RFC 3339 with a `Z` suffix, for example `2026-11-25T10:00:00.000Z`.
- A call's `details.cost` is `{"status", "amount", "currency", "source"}`. `status` is `known` (the provider's reported charge), `estimated` (the operator's rate times the duration) or `unavailable`. `amount` is a decimal string, never a float, and `currency` is an ISO 4217 code. `source` is `provider` or `estimate`. For `unavailable`, all three value fields are `null`. A known cost wins over an estimate. See the [calls reference](calls-reference.md#cost).
- `get_profiles` (REST `GET /api/v1/profiles` and the MCP tool of the same name) lists telephony profiles the caller owns **or was granted**. A granted profile appears with `access: "granted"`, and it is listed only while its owner is an active admin and the caller is active. Demoting or deactivating the owner hides it from the grantee until the owner is restored.
- `connectivity_status` on telephony profiles is the last read-only validation result: `"unknown"` until a validation runs (and again after any change to the profile), then `"verified"` or `"failed"`. `connectivity_reason` gives the fixed reason code for a failure. `access` is `"owner"` or `"granted"`. Validation checks the key, application and number with GET requests only; it never places a call.
- A call's `transcript_available` is true only when a final transcript turn exists. `recording_available` is true when the recording is `complete`, or `partial` with `byte_count` greater than zero. It is false for in-progress, failed and deleted recordings, and when no recording exists. `transcript_available` means only that a final transcript turn exists. It does not mean the transcript is finalized or complete. Before treating a transcript as ready, check the transcript page: `finalized` must be `true`, and `quality_flags` must not include `transcript_in_progress` or `two_party_incomplete`. The transcript endpoint returns a page for any owned call, including one with no turns yet.
- Every `/api/v1` response carries `Cache-Control: no-store`.

## Verifying

```sh
mise exec -- go test -count=1 ./internal/api/ ./internal/service/
```

The OpenAPI drift tests check the documented routes, the error code enum and the call status enum against the code.
