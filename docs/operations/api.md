# REST API v1

CallHarbor serves a versioned REST API under `/api/v1`. The machine-readable contract is `api/openapi.json` (OpenAPI 3.1). The tests in `internal/api` fail if the document and the mounted routes disagree.

## Authentication

Every `/api/v1` route requires a signed-in browser session, carried in the `callharbor_session` cookie. Identity comes only from that session. Anonymous requests receive `401 unauthenticated`.

- **Ordinary routes are scoped to the caller.** They take no user or owner identifier. They return the caller's own data, plus the non-secret fields of profiles that were granted to the caller. Any other user's resource returns `404 not_found`, the same as a missing one.
- **Administrator routes are marked "Admin" in the route table.** Some take a target in the path, such as `/api/v1/users/{user_id}/...`, `/api/v1/admin/calls/{call_id}` or a grant's `{user_id}`. The server checks the caller's role on every request. A session without the administrator role gets `403 forbidden`. The role is never taken from the request.
- **Profile grants** also require that the caller owns the profile. See [Telephony profiles](#telephony-profiles) and [AI profiles](#ai-profiles).

MCP and OAuth tokens are not accepted on `/api/v1`. The MCP endpoint has its own contract; see [oauth-mcp.md](oauth-mcp.md).

## Conventions

### CSRF

Every mutation on a signed-in route must send the `X-CSRF-Token` header with the session's CSRF token. The token is returned as `csrf_token` in the authentication responses. Sign-in itself has no session yet and is not covered.

- On `/api/v1`, a missing or wrong token returns `403 forbidden` and changes nothing.
- On the identity routes outside `/api/v1` (`/api/session`, `/api/users`, `/api/preferences/...`), the same failure returns `403` with the code `csrf_invalid`.

### Errors

Every handled error uses one envelope:

```json
{"error": {"code": "not_found", "message": "call not found"}}
```

| Code | HTTP status | Meaning |
| --- | --- | --- |
| `unauthenticated` | 401 | No valid session |
| `forbidden` | 403 | Authenticated but not allowed, or a missing or wrong CSRF token |
| `insufficient_scope` | 403 | Token scope is too narrow (not used by session routes) |
| `not_found` | 404 | Missing, or owned by another user. The two cases are indistinguishable. |
| `invalid_input` | 400 | Bad body, query parameter or path value, including a non-JSON content type, invalid JSON and unknown fields |
| `conflict` | 409 | State conflict. For an idempotency conflict, the message starts with `idempotency_conflict` or `idempotency_key_expired`. |
| `rate_limited` | 429 | A per-user or installation limit was reached |
| `unavailable` | 503 | A required service or setting is not available (see [Placing calls](#placing-calls)) |
| `internal` | 500 | Unexpected failure. The message is fixed text and never includes the cause; details go to the server log only. One case uses status 503: a telephony profile secret that cannot be stored (see [Telephony profiles](#telephony-profiles)). |

The `message` is English text for display. Some `invalid_input` messages quote the rejected value, such as an unknown `status` filter or a bad phone prefix. Use `code` for program logic. A wrong method on a mounted path returns the router's plain-text `405 Method Not Allowed`, with no envelope.

The identity routes outside `/api/v1` (see [Identity routes](#identity-routes)) use a smaller envelope: `{"error":{"code"}}` with no `message`. Their bad-JSON code is `invalid_json` (400) and their wrong-content-type code is `unsupported_media_type` (415).

### MCP tool errors

The MCP tools use the same codes and the same `{"error":{"code","message"}}` text. There are two kinds of failure:

- **Service errors** come from the shared service layer. The tool result has `isError` set and no structured content, and its text is the envelope.
- **Schema rejections** come from the MCP SDK's JSON schema check before the handler runs. An unknown `status`, a `limit` outside 1 to 100, or a `cursor` over 512 bytes is refused this way. The result has `isError` set, but its text names the rule that failed and is not the service envelope. Clients should check `isError` first and read the envelope only when the text parses as one.

### Pagination

List and feed routes use opaque cursors and a `limit`:

- `GET /api/v1/calls` takes `limit` (1 to 100, default 50) and `cursor`. See [Listing calls](#listing-calls).
- `GET /api/v1/audit-events` takes `limit` (1 to 100, default 50) and `cursor`. See [Audit log](#audit-log).
- `GET /api/v1/calls/{call_id}/events` and `.../transcript` return up to 100 items per page and take `cursor`.

A `next_cursor` of `null` or an empty string means the last page. A cursor is opaque: clients pass it back unchanged and must not parse or build one. A cursor that is malformed, tampered with, from another route, or longer than 512 bytes returns `400 invalid_input`.

### Response conventions

- Timestamps are UTC RFC 3339 with a `Z` suffix, for example `2026-11-25T10:00:00.000Z`.
- Every JSON response under `/api/v1` carries `Cache-Control: no-store`. Recording audio carries `private, no-store`.
- Money is a decimal string, never a float. Currencies are ISO 4217 codes.
- A call's `details.cost` is `{"status", "amount", "currency", "source"}`. `status` is `known` (the provider's reported charge), `estimated` (the operator's rate times the duration) or `unavailable`. `source` is `provider` or `estimate`. For `unavailable`, the three value fields are `null`. A known cost wins over an estimate. See the [calls reference](calls-reference.md#cost).
- `connectivity_status` on AI and telephony profiles is the last read-only validation result. It is `unknown` until a validation runs, and again after any change to the profile. Then it is `verified` or `failed`, with a fixed `connectivity_reason` code for a failure. Validation never places a call.
- A call's `transcript_available` is `true` only when a final transcript turn exists. It does not mean the transcript is complete. Before treating a transcript as ready, check the transcript page: `finalized` must be `true`, and `quality_flags` must not include `transcript_in_progress` or `two_party_incomplete`.
- `recording_available` is `true` when the recording is `complete`, or `partial` with `byte_count` greater than zero. It is `false` for in-progress, failed and deleted recordings, and when no recording exists.

## Idempotency

Commands that create work take an `Idempotency-Key` header. Today that is `POST /api/v1/calls` and the `make_call` MCP tool.

- **Format.** The key is 1 to 128 characters, must be valid UTF-8, and may not contain whitespace or non-printable characters. A missing or invalid key returns `400 invalid_input` before any work starts.
- **Scope.** Keys are scoped to the owner.
- **Replay.** A repeated request with the same key and the same request returns the current call with its original `created_at`. It does not dial again.
- **Conflict.** The same key with a different request returns `409 conflict` with a message that starts with `idempotency_conflict`. The comparison covers the telephony profile, the normalized number, `record`, `max_duration_seconds` when it was sent explicitly, and the canonical brief (by SHA-256). It does not cover the AI profile, which the server selects.
- **Expiry.** A key is honored while its call row exists. After retention has purged the call's brief, transcript and events (see [retention](retention.md)), the call row can remain while its recording is kept. A replay of that key then returns `409 conflict` with a message that starts with `idempotency_key_expired`. Start a new call with a new key. If the whole call row has been removed, the key is no longer known, and a replay places a new call.

## Routes

Each row is one operation in `api/openapi.json`. Paths are listed once, grouped by resource. Unless marked **admin**, a route serves the caller's own data.

### Calls

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/v1/calls` | The caller's calls, newest first, one page at a time. See [Listing calls](#listing-calls) |
| `POST` | `/api/v1/calls` | Queue one outbound call; returns `202`. Requires `Idempotency-Key`. See [Placing calls](#placing-calls) |
| `GET` | `/api/v1/calls/{call_id}` | One call the caller owns |
| `POST` | `/api/v1/calls/{call_id}/hangup` | End a call. The owner, or an administrator for any call. Returns `200`. See [Ending calls](#ending-calls) |
| `GET` | `/api/v1/call-stats` | Call counts, connected calls, task outcomes and cost. See [Call statistics](#call-statistics) |

### Call content

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/v1/calls/{call_id}/brief` | The call's stored brief, or `available: false` once purged. See [Call brief and events](#call-brief-and-events) |
| `GET` | `/api/v1/calls/{call_id}/events` | One page of the call's sanitized event timeline. See [Call brief and events](#call-brief-and-events) |
| `GET` | `/api/v1/calls/{call_id}/transcript` | One page of the call's transcript. See [Call transcripts](#call-transcripts) |
| `GET` | `/api/v1/calls/{call_id}/recording` | The call's recording metadata. See [Call recordings](#call-recordings) |
| `GET` | `/api/v1/calls/{call_id}/recording/audio` | The call's recording audio (WAV). See [Call recordings](#call-recordings) |

### Administrator call content

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/v1/admin/users/{user_id}/calls` | **Admin.** One page of a user's calls, with a stated reason. See [Administrator content access](#administrator-content-access) |
| `GET` | `/api/v1/admin/calls/{call_id}` | **Admin.** One call, with a stated reason |
| `GET` | `/api/v1/admin/calls/{call_id}/brief` | **Admin.** A call's brief, with a stated reason |
| `GET` | `/api/v1/admin/calls/{call_id}/events` | **Admin.** One page of a call's event timeline, with a stated reason |
| `GET` | `/api/v1/admin/calls/{call_id}/transcript` | **Admin.** One page of a call's transcript, with a stated reason |
| `GET` | `/api/v1/admin/calls/{call_id}/recording` | **Admin.** A call's recording metadata, with a stated reason |
| `GET` | `/api/v1/admin/calls/{call_id}/recording/audio` | **Admin.** A call's recording audio, with a stated reason |

### Call policy routes

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/v1/call-policy` | The caller's effective call policy. See [Call policy](#call-policy) |
| `GET` | `/api/v1/users/{user_id}/call-policy` | **Admin.** A user's stored overrides and effective policy |
| `PUT` | `/api/v1/users/{user_id}/call-policy` | **Admin.** Set a user's overrides, which can only tighten the installation policy |
| `GET` | `/api/v1/admin/call-policy-defaults` | **Admin.** The global call guardrail defaults. See [Call policy defaults](#call-policy-defaults) |
| `PUT` | `/api/v1/admin/call-policy-defaults` | **Admin.** Replace the global defaults. See [Call policy defaults](#call-policy-defaults) |

### Profile list route

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/v1/profiles` | The caller's AI and telephony profiles, without secrets. See [Profiles](#profiles) |

### Telephony profiles routes

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/v1/telephony-profiles` | Telephony profiles the caller owns or was granted |
| `POST` | `/api/v1/telephony-profiles` | Create a telephony profile (owner) |
| `GET` | `/api/v1/telephony-profiles/{profile_id}` | One usable telephony profile |
| `PUT` | `/api/v1/telephony-profiles/{profile_id}` | Replace a profile's fields and secrets (owner) |
| `DELETE` | `/api/v1/telephony-profiles/{profile_id}` | Delete a profile not referenced by calls (owner) |
| `POST` | `/api/v1/telephony-profiles/{profile_id}/validate` | Read-only connectivity check (owner) |
| `GET` | `/api/v1/telephony-profiles/{profile_id}/grants` | **Admin owner.** List grants on a profile |
| `PUT` | `/api/v1/telephony-profiles/{profile_id}/grants/{user_id}` | **Admin owner.** Grant a user use of a profile |
| `DELETE` | `/api/v1/telephony-profiles/{profile_id}/grants/{user_id}` | **Admin owner.** Revoke a grant |

### AI profiles routes

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/v1/ai-profiles` | AI voice profiles the caller owns or was granted. See [AI profiles](#ai-profiles) |
| `POST` | `/api/v1/ai-profiles` | Create an AI profile; the first one becomes the default |
| `GET` | `/api/v1/ai-profiles/{profile_id}` | One AI profile the caller owns |
| `PUT` | `/api/v1/ai-profiles/{profile_id}` | Replace an AI profile's fields; resets connectivity to `unknown` |
| `DELETE` | `/api/v1/ai-profiles/{profile_id}` | Delete an AI profile that no call references |
| `PUT` | `/api/v1/ai-profiles/{profile_id}/default` | Make this AI profile the default |
| `POST` | `/api/v1/ai-profiles/{profile_id}/validate` | Read-only connectivity check |
| `GET` | `/api/v1/ai-profiles/{profile_id}/grants` | **Admin owner.** List grants on an AI profile |
| `PUT` | `/api/v1/ai-profiles/{profile_id}/grants/{user_id}` | **Admin owner.** Grant a user use of an AI profile |
| `DELETE` | `/api/v1/ai-profiles/{profile_id}/grants/{user_id}` | **Admin owner.** Revoke an AI profile grant |

### ChatGPT connection

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/v1/chatgpt-connection` | The caller's ChatGPT connection status. See [ChatGPT account](#chatgpt-account) |
| `POST` | `/api/v1/chatgpt-connection/authorize` | Start a ChatGPT sign-in and return the authorization URL |
| `POST` | `/api/v1/chatgpt-connection/callback` | Finish a sign-in with the pasted callback address, `{"callback_url": string}` |
| `DELETE` | `/api/v1/chatgpt-connection` | Disconnect the caller's ChatGPT account |
| `GET` | `/api/v1/chatgpt-connection/models` | Models the caller's ChatGPT account lists, fetched on each call |

### Installation AI settings

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/v1/admin/ai-profile-default` | **Admin.** Read the installation default AI profile |
| `PUT` | `/api/v1/admin/ai-profile-default` | **Admin.** Set or clear the installation default AI profile |
| `GET` | `/api/v1/admin/ai-endpoint-policy` | **Admin.** Read who may use private AI endpoints |
| `PUT` | `/api/v1/admin/ai-endpoint-policy` | **Admin.** Set who may use private AI endpoints |

### Administration

| Method | Path | Purpose |
| --- | --- | --- |
| `POST` | `/api/v1/users/{user_id}/sessions/revoke` | **Admin.** End a user's live web sessions and OAuth connections. See [User sessions and connections](#user-sessions-and-connections) |
| `GET` | `/api/v1/audit-events` | **Admin.** One page of the audit log, with filters. See [Audit log](#audit-log) |
| `GET` | `/api/v1/storage` | **Admin.** Storage usage, recording rows by status, retention policy and last sweep. See [Storage usage](#storage-usage) |
| `GET` | `/api/v1/admin/diagnostics` | **Admin.** Installation diagnostics. See [Diagnostics](#diagnostics) |

Only these operations are mounted. Other methods on these paths return `405 Method Not Allowed`. The routes under `/api/preferences/...` and the identity routes under `/api/...` are not in the OpenAPI document. Their behaviour is described in [Preferences](#preferences) and [Identity routes](#identity-routes).

### Planned operations

`api/openapi.json` has no `x-callharbor-availability` markers, so no operation is declared as planned. `PlannedRoutes` in `internal/api/v1.go` is empty, and the server answers no planned path. The mechanism that would answer a planned path is tested with synthetic routes in `internal/api/planned_test.go`. `internal/api/openapi_test.go` checks that `PlannedRoutes` matches the operations marked planned in the document.

## Call recordings

A call's recording is a two-channel 16-bit PCM WAV at the leg's sample rate. Channel 0 is the remote party and channel 1 is the agent audio that was played. The file is stored encrypted and decrypted only for an authorized read; see [recording-encryption.md](../security/recording-encryption.md).

- `GET /api/v1/calls/{call_id}/recording` returns the metadata (`RecordingMetadata` in the OpenAPI document). It never returns audio and never returns a storage path. The MCP tool `get_recording` returns the same fields.
- `GET /api/v1/calls/{call_id}/recording/audio` returns the WAV audio.

Both are owner-scoped. A call owned by another user and a call that does not exist return the same `404 not_found` with the body `call not found`. A call with no servable recording returns `404 not_found` with the body `recording not available`. That covers no recording row, a `failed` or `deleted` recording, and a finalized recording with no audio. A call placed while its owner had not opted in to recording has no recording row, so it gets the same response.

Metadata returns `200` for a recording that is still in progress, with `status: recording`.

### Audio status codes

- `200`: the full WAV. The body is a 44-byte header followed by the PCM.
- `206`: one byte range, for a single-range `Range` header. The response carries `Content-Range`. Multi-range requests are answered as `multipart/byteranges`, as Go's `http.ServeContent` does.
- `416`: the range is not satisfiable. The response carries `Content-Range: bytes */<size>`.
- `404` `not_found`: as above.
- `409` `conflict`: the recording is still in progress (`status` is `recording`).
- `503` `unavailable`: the recording service is not configured on this server, so the audio cannot be decrypted or served.
- `500` `internal`: the file could not be read, or the audit write failed.
- `401`: no session.

### Audio headers

`Content-Type: audio/wav`, `Cache-Control: private, no-store`, `X-Content-Type-Options: nosniff`, `Accept-Ranges: bytes`. `Content-Length` is set from the audio size. `Content-Disposition` is `inline` by default. With `?download=1` it is `attachment; filename="call-<id>.wav"`, where the call id is sanitized: any character other than a letter, digit, `-` or `_` becomes `_`.

### Mid-stream failure

Audio is decrypted segment by segment. If a segment fails authentication after the response has started, the server aborts the connection. The client receives a truncated body and no error status. The server logs the cause without the audio. A client must check the byte count against `Content-Length` and must not treat a short body as complete.

### Audit

Every metadata read writes `recording.read`. Every audio read writes `recording.audio_read`. Refused reads are audited too, with `outcome` set to `denied` and a `reason` in the detail, such as `in_progress` or `unreadable`. The detail never holds file paths or audio. For audio reads it records the `Range` header, truncated to 64 bytes. An audit write failure fails the request with `500` and the `internal` envelope.

### Recording flags

`quality_flags` lists what degraded the recording. The vocabulary is:

- `caller_gap_filled`, `caller_frames_dropped`
- `agent_playout_estimated`, set on every recording, because agent timing comes from a model of the playout queue
- `agent_interrupted`, `agent_playout_unconfirmed`, `agent_overlap_dropped`
- `write_failed`, `backpressure`, `recording_damaged`, `recovered_after_restart`
- `stream_reconnected_not_recorded`

`recording_damaged` means the file was damaged after its first segment on restart, so the audio ends where the damage starts. `agent_overlap_dropped` means agent audio that overlapped audio already written was not recorded. `stream_reconnected_not_recorded` means the call's media stream reconnected after its recording was finalized. The reconnected audio is not in the file, and the status is `partial`.

### Recording setup failure

A recording that cannot start does not refuse the call. The call runs without a recording: the failure is logged, the media is not tapped, and the row is finalized `failed` when it was already inserted. A reconnect of a call whose recording is still in progress marks nothing; the startup sweep settles that row.

## Preferences

These routes are under `/api/preferences/...`. They are not in the OpenAPI document. Each is session-authenticated and self-only. An administrator cannot read or change another user's preference through them.

### Recording opt-in

`GET` and `PUT /api/preferences/recording` control the owner's recording.

- `PUT` requires the CSRF header.
- The body is strict JSON, `{"enabled": bool, "acknowledged": bool}`. Unknown fields are refused with `400 invalid_json`.
- Turning recording on needs `acknowledged: true`. Otherwise the request gets `400 invalid_input`. Turning it off never needs an acknowledgement.
- The response is `{"enabled", "acknowledged_at", "retention_days"}`. `retention_days` is the effective recording retention: the owner's stored value clamped to the installation maximum.
- Each change writes a `recording.preference_changed` audit event. Its detail holds only `from_enabled` and `to_enabled`.
- The admin user update accepts only `role` and `active`. It cannot change a user's recording setting.

### Retention windows

`GET` and `PUT /api/preferences/retention` control the owner's recording and transcript windows.

- `PUT` takes both fields, `{"recording_retention_days", "transcript_retention_days"}`. Each must be from 1 to the installation maximum for its kind. Otherwise the request gets `400 invalid_input`. Both fields are required.
- `PUT` requires the CSRF header.
- The response reports the stored values, the effective values and the maximums.
- Each change writes a `retention.preference_changed` audit event with the before and after values.
- Retention never changes the recording opt-in. See [retention.md](retention.md#preference-api).

## Call transcripts

`GET /api/v1/calls/{call_id}/transcript` returns one page of a call's transcript. It is also available as the MCP tool `get_transcript`, with the same fields.

- **Ownership.** Only the call's owner can read it. A call owned by another user, or a missing call, returns `404 not_found` with the same message, and no turn text.
- **Pages.** A page holds up to 100 turns in `seq` order. An owned call with no turns yet returns a page with an empty `turns` list. Pass `next_cursor` back as `?cursor=` for the next page. The cursor is opaque, and it is empty on the last page. A cursor longer than 512 bytes, or one that does not decode, returns `400 invalid_input`.
- **Turns.** Each turn is the latest revision of one `seq`. A later `revision` replaces an earlier one and never edits it. `speaker` is `assistant`, `callee` or `system`. `finality` is `partial` or `final`. `started_ms` and `ended_ms` are millisecond offsets on the timeline named by `timing_source`. `ended_ms` is `null` when unknown.
- **Fidelity.** `fidelity` says how far the text matches what was heard and played:
  - `played`
  - `interrupted_text_includes_unplayed`: the text includes audio that was generated but cut off before it played
  - `playout_unconfirmed`
  - `not_played`
  - `provider_asr_approximate`: approximate text from the provider's recognition or, on `realtime_ws`, from the voice model's out-of-band transcription. Such text is flagged `caller_text_model_derived` and is not an exact record.
  - `unavailable`
- **Timing.** `timing_source` is `provider` (the voice provider's session timeline) or `local_receive` (when CallHarbor received the event). `generated_ms` and `played_ms` are `null` when unknown. `played_is_estimate` is `true` when `played_ms` is inferred rather than confirmed.
- **Identifiers.** Provider identifiers appear as `correlation_id`, `provider_item_id` and `source_ids`.
- **Page flags.** `quality_flags` on the page merges the call's stored flags with three derived ones: `transcript_in_progress` while the media run is open, `no_media_session` when the call never reached a media run, and `transcript_not_finalized` when a transcript run started but the call ended without a finalized summary. `finalized` is `true` once a finalized summary is stored.

The flags are open-ended strings, so clients must accept values they do not know. These flags have documented meanings:

| Flag | Meaning |
| --- | --- |
| `caller_transcript_pending` | A caller turn whose transcription has not resolved. Never shown as complete. |
| `caller_text_model_derived` | Caller text produced by the configured voice model. It is approximate. |
| `caller_transcript_failed` | A caller turn whose transcription failed, was rejected, timed out or was cancelled. |
| `caller_transcript_unresolved` | A caller turn still pending when the call ended. |
| `caller_text_empty` | A successful transcription with no text. |
| `playout_attribution_local` | Marks every Live agent turn. Its playout is attributed by local rules, not by the provider. |
| `playout_updated` | Playout evidence changed after the final text, without the text changing. |
| `provider_id_invalid` | An oversized provider identifier was dropped, not stored, and not remembered for replay. The protocol adapters already end the session on any provider id over 128 bytes, so this flag is a backstop. |
| `transcript_not_finalized` | A transcript run started, but the call ended without a finalized transcript summary. |
| `corrected` | The final text changed after a final revision had been written. |

The rest of the vocabulary is `caller_transcript_unavailable`, `transcript_in_progress`, `no_media_session`, `two_party_incomplete`, `agent_text_includes_unplayed`, `agent_text_not_played`, `playout_unconfirmed`, `timing_local_receive`, `turns_grouped_locally`, `events_dropped`, `text_truncated`, `provider_turn_incomplete`, `out_of_order_fragments`, `agent_transcript_missing` and `unexpected_caller_transcription_ignored`. Their producers are in `internal/transcript/recorder.go`.

- `caller_transcript_unavailable` is not set on `realtime_ws` for a protocol with out-of-band caller text. The flag is set when the protocol reports no caller transcript capability (`internal/transcript/recorder.go:1225-1226`).
- On `realtime_ws`, the out-of-band caller path reports its state with the flags above.
- A Live agent turn is grouped by local utterance, using the local caller-speech edges. One provider-timeline exception applies: a timed delta joins the previous utterance's turn (`correlation_id` `utterance:N-1`) when a caller fragment shows it is late, and only one step back. The rule is detailed in [FEASIBILITY.md](../protocol/FEASIBILITY.md).

- **Provider events.** The call timeline keeps each provider event as its type, provider event, item and response IDs, correlation, and safe scalar diagnostics (for example status, usage and error code). This follows `.agents/ARCHITECTURE.md`, which requires raw provider IDs and diagnostic metadata to be kept separately. Verbatim raw provider payloads are not stored. Transcript text lives in the transcript turns, and audio lives in the recording. Transcript text is stored in SQLite without app-level encryption. Secrets use AES-GCM via `internal/secrets`.

### Two-party transcript on `realtime_ws`

On `realtime_ws`, the caller's (`callee`) text is requested through an out-of-band response from the same configured voice model, for each caller audio item. The text is model-derived and approximate, with local receive timing. It is flagged `caller_text_model_derived` and `timing_local_receive`. It is not a dedicated ASR or transcription service, and it is never labelled verbatim.

This path is verified only against CallHarbor's independent emulators. Whether the real endpoint accepts these responses, and what extra quota they use, is **unverified** (open risk R18 in [FEASIBILITY.md](../protocol/FEASIBILITY.md)). Optional external validation may check it, and such a check may incur provider charges.

Do not treat a transcript from this path as a complete record of both parties unless the page carries no `two_party_incomplete` flag.

**Failure handling**

- **Rejected.** The endpoint answers with an `error` that names the request's event id. The caller turn is `caller_transcript_failed` with `out_of_band_rejected:<code>`. An `invalid_request_error` also marks the endpoint unsupported, so later caller items fail `out_of_band_unsupported` with no request sent. A rate limit or server error fails only its item when it names the request's event id. An error that names a CallHarbor out-of-band event id (`ch_oob_` requests or `ch_oob_cancel_` cancels) is never a call error, even when its request has already finished. It is dropped.
- **Ignored.** The response carries the purpose echo but a non-null `conversation_id`, so the endpoint did not honour `conversation: "none"`. The item fails `conversation_not_none` and the endpoint is unsupported. Audio from the response fails the item `modalities_ignored`, and CallHarbor cancels that response only. A response with more than 32 text parts fails the item `output_parts_limit` and keeps the text already streamed. A response whose caller text exceeds 32 KiB fails the item `output_text_limit`. The text is measured per part as the larger of the part's streamed deltas and its `output_text.done` text, summed over the parts. A completed `response.done` output used as the final is measured too. The over-limit delta is not forwarded, and the text already streamed is kept.
- **Unresolved.** Caller text is provisional until the request's own `response.done` completes. A request with no terminal event after 30 s fails `timeout` when the next server message is read, even if its text already streamed. It becomes `caller_transcript_unresolved` at close. A caller turn still pending at close is `caller_transcript_unresolved`.
- **Not attributable.** An `error` with no `error.event_id` is attributed to the only pending request only when no other request is pending, that request has no response id yet, and `error.param` is empty or starts with `response`. Any other such error is an ordinary call error. A heuristic-attributed error fails only its item and never latches the endpoint, whatever its type.

Every failure keeps the transcript incomplete (`two_party_incomplete`). A caller turn with partial text and no final is not complete, even when it has text.

**Empty output.** A response that completes with no speech and no text is a successful empty transcription (`caller_text_empty`). This does not make the transcript incomplete by itself. A response with non-text output and no text part is `missing_text`, which is a failure.

**Timing bound.** Writes for out-of-band requests and cancels use a 5 s deadline, detached from the read context so a frame is never cut mid-write. The timeout check runs when a server message is read. A silent socket is not woken by a timer.

**Audit.** Every read that returns a page, and every refused read of a foreign or missing call, writes a `transcript.read` event to the audit log. A read whose audit write fails returns `500 internal` and no transcript.

## Call brief and events

`GET /api/v1/calls/{call_id}/brief` returns the instructions a call was placed with. Its JSON is `{"call_id", "available", "version", "sha256", "brief"}`. `brief` is `{"recipient", "language", "objective", "context", "instructions", "constraints", "fallbacks", "success_criteria"}`. Every field is present: an absent text field is `""` and an absent list is `[]`. No field is truncated. `sha256` is the digest of the stored canonical brief.

- **Purged brief.** The call exists but its brief was purged by retention. The response is `200` with `available: false`, and `version`, `sha256` and `brief` are `null`.
- **Ownership.** A call owned by another user and a missing call both return `404 not_found` with the same body.

`GET /api/v1/calls/{call_id}/events?cursor=` returns one page of the call's timeline, in `seq` order, up to 100 events. The page is `{"call_id", "events", "next_cursor"}`. Each event is `{"seq", "kind", "state", "reason_code", "provider", "correlation_id", "occurred_at", "detail"}`. The nullable fields are `null` when unknown.

- **Detail.** `detail` is an allowlist of non-content scalars: `code`, `reason`, `status`, `audible`, `played_ms`, `sent_ms`, `caused_by`, `turn_seq`, `quality_flags` and `invalid`. A value that breaks its bound is dropped, never truncated:
  - `code`, `reason` and `status` are provider tokens. They keep only letters, digits, `_`, `.` and `-`, up to 128 characters. Free text with spaces, quotes or other punctuation is dropped.
  - `caused_by` is either a local caller turn, `caller_turn:N` with `N` a positive number, or the fixed value `provider_speech_start`, which stands for a barge-in triggered by the provider's speech start.
  - Flags are at most 64 characters, and at most 20 flags are kept.
  - Keys outside the allowlist, nested objects and transcript text never appear.
- **Assessments.** For `assessment.reported`, `detail` holds only `invalid`. The report's canonical payload is never returned.
- **Never returned.** `payload_json` and `provider_event_id` are not exposed. Provider event ids are never returned in any field.
- **Ownership.** As for the brief: a foreign or missing call returns the same `404 not_found`.

**Audit.** Every read writes one audit event: `call.brief_read` for the brief and `call.events_read` for the timeline. A successful read is recorded with `outcome` `success`. A refused foreign or missing call is recorded with `denied` and the detail `{"reason":"not_found"}`. A failed audit write returns `500 internal` and no content.

## Listing calls

`GET /api/v1/calls` uses keyset pagination over `(created_at DESC, id DESC)`. Only the caller's own calls are listed.

- `limit`: integer from 1 to 100. Defaults to 50. `0`, values above 100, and non-integers return `invalid_input`.
- `cursor`: the opaque `next_cursor` from the previous page. A missing or empty cursor means the first page. A malformed or tampered cursor returns `invalid_input`. A cursor longer than 512 bytes returns `invalid_input` and is never decoded or sent to the database.
- A cursor timestamp with a non-UTC offset, such as `+02:00`, names the same instant and is normalized to UTC. Sub-millisecond digits are truncated to milliseconds.
- `status`: optional. One of `queued`, `initiating`, `ringing`, `active`, `ending`, `ended`, `failed`. Any other value returns `invalid_input`.
- `outcome`: optional. One of `success`, `partial`, `failed`, `unknown` or `pending`. `pending` matches calls whose `task_outcome` is not yet recorded (`null`). Any other value returns `invalid_input`.
- `q`: optional free-text search over the call's `to_number` and its brief `recipient`. It is trimmed, and more than 100 characters returns `invalid_input`. The match is a case-insensitive literal substring test, so `%` and `_` are ordinary characters. Spaces, dashes and parentheses are also removed from `q` when it is matched against `to_number`, so `+1 415 555` finds `+14155550111`. A `q` that is only separators matches nothing. A call whose brief was removed by a retention purge matches only on `to_number`.

Filters combine with AND, and the keyset cursor stays valid across filtered pages. Cursors are opaque and should not be parsed or constructed by clients.

## Call statistics

`GET /api/v1/call-stats` returns aggregates over the caller's own calls. It needs a session and the read scope. It is REST only; no MCP tool exposes it.

- `days`: optional integer from 1 to 3650. When present, only calls created in the last `days` days are counted, measured from the server clock as `created_at >= now - days`. A missing value means all time. `0`, negative, out-of-range, empty or non-integer values return `invalid_input`.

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
- Cost is classified as a call's `details.cost` is. A provider-confirmed success is `confirmed`. Otherwise a recorded estimate is `estimated`. Otherwise the call counts in `unavailable_calls`. Each currency's amount is a decimal string, and currencies are sorted. Each call is counted in one group only.

## Call view fields

Each call (on `GET /api/v1/calls/{call_id}`, list items, and the MCP tools `get_call` and `list_calls`) also includes:

- `recipient`: the brief's recipient, or `null` when there is no brief (after a retention content purge) or the recipient is empty.
- `answered_at`: the earliest time the callee answered, or `null` when the call was never answered. This is connected time, not task success.
- `duration_seconds`: whole seconds from `answered_at` to `ended_at`, never negative. It is `null` unless both exist. This is connected talk time, not billed time.

## Task outcome

Every call has two separate facts. Neither implies the other.

- `technical_status` says what the telephony and media path did: `queued`, `initiating`, `ringing`, `active`, `ending`, `ended` or `failed`. A successful dial or a normal hangup reaches `ended` without any claim about the task.
- `task_outcome` says whether the task was achieved: `success`, `partial`, `failed` or `unknown`. It is `null` until the outcome is evaluated.

A normal hangup is never `success`. A call that was never answered is `failed`, with a technical reason code. An answered call with no verified evidence of the task being done is `unknown`.

`details.task_assessment` gives the reasoning behind `task_outcome`. It is `null` until an outcome is recorded. Then it is an object:

- `reason_codes`: ordered, de-duplicated codes (below).
- `evidence`: up to 32 references. Each has `kind` (`transcript_turn` or `call_event`), `seq`, and where relevant `criterion` (1-based into the brief's success criteria), `met`, `speaker`, `fidelity` or `code`. Evidence is a reference, not content: it never carries the callee's words. To read the words at a `transcript_turn` `seq`, use the audited [transcript endpoint](#call-transcripts), which records a `transcript.read` event. The raw `assessment.reported` call event keeps the voice model's evidence quote for the outcome worker only. No REST or MCP response returns it. `PurgeCall` removes it with the call's other transcript data, and any future transcript-only retention must scrub it as well.
- For `call_event` evidence, `seq` is the call event's own sequence number, the `seq` returned by `GET /api/v1/calls/{call_id}/events`. It is separate from the transcript turn `seq`.
- `met` is set only on transcript evidence that names a criterion. It is omitted for `call_event` evidence and for outcome-level quotes.
- `source`: `technical` when no voice-session self-report was used, or `voice_session` when the outcome rests on one.
- `assessed_at`: the RFC 3339 UTC time the outcome was recorded. Recording the outcome does not change the call's `updated_at`. Watch `task_outcome` or `task_assessment.assessed_at` to see that it has been recorded.

The same object appears on `GET /api/v1/calls/{call_id}`, on list items, and on the MCP tools `get_call` and `list_calls`.

### Reason codes

`reason_codes` mixes two vocabularies. The call's technical reason is unchanged and stays in `details.outcome_reason_code`.

Technical codes name what happened on the call: `no_answer`, `busy`, `rejected`, `call_failed`, `media_failed`, `transcript_unavailable`, `transcript_incomplete`, `no_conversation`.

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
| `evidence_unverified` | A quote did not match a final callee turn, was too weak (fewer than 3 words and 12 letters), or was negated (see [Evidence semantics](#evidence-semantics)). |
| `evidence_missing` | A required criterion has no verified evidence. |
| `evidence_truncated` | Evidence was cut to the 32-item bound. |
| `criteria_unmet` | A success claim has some criteria met but not all. |
| `constraint_violated` | A brief constraint was reported as not respected. |
| `constraint_unreported` | A success omitted a brief constraint. An omitted constraint is not treated as respected. |
| `evaluation_bound_exceeded` | The call's transcript is larger than the evaluation bound. The result is `unknown`, so the call is not retried forever. |
| `evaluation_input_invalid` | The call's stored brief or facts cannot be read. The result is `unknown`, so the call is not retried forever. |

### Evidence semantics

- A quote matches a transcript turn by whole words, after lowercasing, removing apostrophes, and turning every other non-letter, non-digit character into a space. A match must start and end on a word boundary, so `no` never matches inside `not`. This is not a substring match. Quotes longer than 500 characters are unverified.
- A quote needs at least 3 words or 12 letters after normalization. A shorter quote such as `yes` is unverified, so it can never make an outcome a success.
- Negation applies only to a met quote. A met quote is unverified when:
  - a negating word is among the two words immediately before it, whatever punctuation sits between them. So `I'm afraid not, table for two is booked` and `Not tonight; table for two is booked` do not verify;
  - or a negating word appears earlier in the same clause, in the same callee turn. The negating words are `not`, `never`, `cannot`, `can't`, `won't`, `don't`, `isn't`, `unable`, `nobody`, `nothing`, `neither`, `nor`, `without`, `unsure` and `whether`. A clause ends at a comma, semicolon, colon, sentence punctuation or a dash (`-`, `–`, `—`). It does not end at a full stop after an abbreviation or an initial such as `Dr.` or `p.m.`, or at a hyphen inside a word such as `re-book`. So `we cannot book a table for two` does not verify `book a table for two`, and neither does `I don't think your table for two is booked yet`, `I am not sure your table for two is booked`, `we can't confirm whether your table for two is booked` or `it's not true that your table for two is booked`. By contrast, `Don't worry, your table for two is booked` verifies, because the comma ends the clause;
  - an n't contraction (see below), such as `didn't`, `couldn't`, `wasn't`, `wouldn't` or `haven't`, is among the two words immediately before the quote or earlier in its clause;
  - the quote itself is negative: it contains a negation word or contraction, or `no` followed by a word with no comma or sentence punctuation between them. So `could not book a table for two` and `no table for two at eight` never verify a met criterion.
- An apostrophe joins the letters on either side into one word, so `can't` is `cant`. The apostrophe characters are `'`, `’` (U+2019), `‘` (U+2018), `ʼ` (U+02BC), `＇` (U+FF07), the prime `′` (U+2032) and the backtick. A word is joined only when a letter follows the apostrophe, so a quoted word such as `'agent'` is not negated. A joined word is an n't contraction only when the letters after its last apostrophe are exactly `t` and the word ends in `nt`. So `didn't`, `couldn't` and `haven't` negate, but `l'instant` and `O'Grant` do not.
- `no` negates only when it is the word immediately before the quote, with no comma or sentence punctuation between them. So `No problem, booked a table for two` verifies, and `No table for two` does not.
- A matched span must not cross a sentence end. `!` and `?` always end a sentence. A `.` ends one only when it is followed by whitespace and then an uppercase letter, or by the end of the text, and the word before it is not a single letter, all digits, or one of `mr`, `mrs`, `ms`, `dr`, `st`, `jr`, `sr`, `vs`. A `.` between two digits is part of a number. So `8 p.m. tonight`, `8.30`, `$12.50` and `Dr. Smith` do not end a sentence, but `We cannot. Book a table` and `Lunch is free. Book a table` do.
- The negation scope is a heuristic, not a parser. It fails safe in one direction: a negating word in the two-word window or earlier in the clause counts, even when it does not negate the quote. A real confirmation can be marked unverified this way, but it is never a false success. For example, `never mind, book a table for two` does not verify a met criterion, because `never` is two words before the quote. `Don't worry, your table for two is booked` verifies, because `Don't` is outside the window and the comma ends its clause. The list of negating words is a judgment call. An uncertain statement is not a confirmation, so those words fail safe.
- A quote for an unmet criterion, such as a refusal, is never checked for negation. Outcome-level quotes are not checked for negation under a failed outcome, because any verified quote supports failure.
- A quote resolves to the earliest final callee turn that fully supports it, by the same rule used to verify it. Only final callee turns can support evidence. Caller turns and partial turns never do. An unmatched quote stays unverified.
- A final callee turn makes a call answered only when the call's effective reason is not `no_answer` or `busy`, or an answered event exists. Carrier early media can produce a callee turn for a call that never connected.
- Callee turns are the words the other party spoke. On `realtime_ws` the transcript of those words is model-derived and approximate. Verification proves provenance only: the quoted words appear in the stored transcript of the callee. It does not prove the meaning or the truth of what was said. A callee can also say words that instruct the model (prompt injection). Such words are still only text. They can be quoted only if they appear in the transcript, and they cannot make an outcome a success without the rules above holding.
- Verified evidence is kept on `unknown` results too, so a reader can see which references were checked. The result stays `unknown`, and the evidence does not make it a success.
- A quote for a criterion the session reported not met (`met: false`) is kept as evidence, for example a refusal. It never counts toward success or partial.
- Evidence is bounded to 32 items. Excess items add `evidence_truncated`.

### Deciding the outcome

- `success` needs a success reason, every brief constraint reported and respected, every criterion reported met and verified, a finalized transcript and no media failure. A brief with no criteria needs at least one verified met quote. Quotes may be given at the outcome level (`evidence_quotes`) for this.
- `partial` needs at least one verified, met criterion. A partial claim with a success reason is `assessment_contradictory`.
- `failed` needs at least one verified quote, on any criterion or at the outcome level, such as a refusal or a voicemail greeting. A failed claim with a success reason is `assessment_contradictory`.
- Whether each brief constraint was respected is the voice model's report (`respected: true`). It is not verified against the transcript evidence. Only the criteria are checked against the callee's words.
- An omitted brief constraint in a success is `constraint_unreported`.
- Valid reports that disagree on the outcome are `assessment_conflicting`.

### Voice-session assessment

The outcome is assessed only from the voice session that handled the call. No other model is used.

- On `realtime_ws` calls, the model is offered one tool, `report_task_outcome`. It reports `success`, `partial` or `failed`, a closed-set reason, a met or not met flag per criterion with the callee's exact words, and a respected or not respected flag per constraint. CallHarbor acknowledges each valid report and never asks the model to speak in reply.
- On `live_ws` calls no assessment is collected. The result carries `assessment_unsupported` and is `unknown`, unless the call was never answered.
- A report that fails validation is stored only as an invalid marker, never its raw arguments. It adds `assessment_invalid`. CallHarbor acknowledges an invalid report that has a usable call id with the function output `{"status":"invalid"}`, so the model's call does not wait. A report with no usable call id has nothing to answer and gets no acknowledgement. A usable report is acknowledged with `{"status":"recorded"}`. A report with no response id is still acknowledged as recorded, as the protocol requires, but it is never stored as an assessment.
- The report's criteria and constraints are bounded to 20 items each, the same limit as the brief's success criteria and constraints.
- Evidence cites the callee's words only. On `realtime_ws` calls the callee's stored text is model-derived and approximate. It can be quoted as evidence, and verification proves only that the quoted words appear in that stored text.
- A report is evidence only when its own response's `response.done` completes with status `completed`. A report whose response is cancelled, incomplete or failed, or never reports done, yields `unknown` with `assessment_missing`. This is emulator-verified only.
- Whether the real Realtime endpoint accepts this tool and calls it reliably is **unverified** (open risk R19 in [FEASIBILITY.md](../protocol/FEASIBILITY.md)). Until that is checked, a missing report, or one whose response failed, yields `unknown` with `assessment_missing`, and an invalid report yields `unknown` with `assessment_invalid`.

### Timing

A terminal call is evaluated once its transcript is finalized, or 2 minutes after it ended, whichever comes first. When there is no finalized transcript, a call that hung up before its answered signal arrived can still be completed by a late answered signal within that time. A transcript that started but is still unfinished after 2 minutes is reported as `transcript_incomplete`. An answered call with no transcript run is reported as `transcript_unavailable`. The outcome is recorded once and is not changed later.

### Outcomes for existing calls

Migration `0010_task_outcome` adds the task-outcome columns with no value, so every call that existed before it is unassessed. The migration does not backfill outcomes. The worker assesses those terminal calls in batches of `BatchSize` (16 by default) per tick, oldest ended first. Until a call's batch runs, `task_outcome` and `task_assessment` are `null`. An answered call with no voice-session report becomes `unknown`, with `assessment_missing` on `realtime_ws` or `assessment_unsupported` on `live_ws`. `assessed_at` is the time the worker recorded the outcome, not the time the call ended.

## User sessions and connections

`POST /api/v1/users/{user_id}/sessions/revoke` is administrator-only and needs the CSRF header. In one transaction it revokes every live web session and every live OAuth grant family of the user, and writes a `user.sessions_revoked` audit row. The response is:

```json
{ "sessions_revoked": 1, "oauth_grants_revoked": 1 }
```

- The audit row records counts only, in `detail`: `{"sessions":n,"oauth_grants":m}`. It never records a token, a session value or a client secret.
- An administrator's own id is refused with `400 invalid_input`. Sign out to end your own session.
- An unknown user is `404 not_found`, and nothing changes.
- A non-administrator gets `403` and a `denied` audit row. A bad CSRF token gets `403` with no change.

The administrator user lists also carry two additive integers, on `GET /api/users` and `GET /api/users/{id}`:

- `active_sessions`: web sessions that would still authenticate now. They are not revoked, not past the absolute expiry, and were last seen within the 30-minute idle window.
- `oauth_connections`: OAuth grant families that are not revoked.

Only administrators see these fields. A non-administrator gets `403` on `GET /api/users`. On `GET /api/users/{id}` they get the base view for their own id, and `403` for any other id. The contract is `SessionsRevoked` in `api/openapi.json`.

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

- A refused read is audited as `audit.read` with outcome `denied`, and the caller gets `403`. A successful read is not audited, so reading the log does not add rows to it.
- `detail` is the stored JSON parsed as an object. A value that does not parse as an object, or is longer than 4096 bytes, is returned as `{}`, so one bad row cannot fail a page.
- The writers of `detail_json` hold fixed codes, counts and setting values. They never store a secret, token, session value, key, recording path or transcript text. Two details carry caller-supplied text: `admin.content_access` stores the typed `reason` (3 to 200 characters, trimmed), and `recording.audio_read` stores the request's `Range` header, truncated to 64 bytes.

The table below covers the administrator AI settings and AI-profile sharing actions only. A `denied` row records the caller's real role. A request with no session is not audited.

| Action | Written when |
| --- | --- |
| `ai_endpoint_policy.update` | A change succeeds (`success`). An invalid body or value by an administrator is `denied`, and so is a non-administrator's write. |
| `ai_endpoint_policy.read` | A non-administrator's read is refused (`denied`). |
| `ai_profile.installation_default` | A change succeeds (`success`). An invalid body, or an unknown or not-shareable profile, by an administrator is `denied`, and so is a non-administrator's write. |
| `ai_profile_default.read` | A non-administrator's read is refused (`denied`). |
| `ai_profile.grant`, `ai_profile.revoke` | A grant or revoke succeeds (`success`), or is refused (`denied`). |
| `ai_profile.grants_list` | A refused grant-list read is `denied`. A successful list is not audited. |

The contract is `AuditEventsPage` in `api/openapi.json`. The indexes behind the filters are added by migration `0014_audit_read_indexes`.

## Profiles

`GET /api/v1/profiles` returns the caller's AI and telephony profiles, without secrets. It is the same data as the MCP tool `get_profiles`.

- Each AI profile includes `access` (`owner` or `granted`), `connectivity_status` and `connectivity_reason`. Each also has `is_default`. For an owned profile it marks the caller's own default. For a granted profile it is `true` only when that profile is the installation default.
- Each telephony profile includes `access` (`owner` or `granted`), `connectivity_status` and `connectivity_reason`.
- A telephony profile shared with the caller appears with `access: "granted"`. It is listed only while its owner is an active administrator and the caller is active. Demoting or deactivating the owner hides it from the grantee until the owner is restored.

## AI profiles

AI profiles are served under `/api/v1/ai-profiles`, as listed in the routes above. They use the browser session, and mutations also need the `X-CSRF-Token` header. A granted profile appears only in the list. Reading, changing or validating a profile by id is for its owner, and anyone else gets `404 not_found`, the same as for a missing one.

- **Error codes.** The codes are those in [Errors](#errors). On these routes they are `unauthenticated` (401), `forbidden` (403, a missing or wrong CSRF token), `not_found` (404), `invalid_input` (400, including a non-JSON content type, invalid JSON and unknown fields), `conflict` (409, a name clash, a profile in use, or a stale validation), `rate_limited` (429), `unavailable` (503, the master key is missing or validation is disabled) and `internal` (500). The `message` is a fixed English string for each case and never echoes input, provider text or a secret.
- **Deprecated alias.** `/api/ai-profiles`, with `/{id}`, `/{id}/default` and `/{id}/validate`, is served by the same handler. It is deprecated. The web UI uses `/api/v1/ai-profiles`. Clients should read `error.code` from the list above and use `error.message` for display.
- **Ids.** The server generates `id` as `ai_` plus 22 base64url characters. A request that sends `id` is refused with `400 invalid_input`, because the field is not accepted.
- **Concurrency.** `updated_at` is the stored revision. A validation that finishes after the profile changed returns `409 conflict` and does not overwrite the newer edit.
- **Validation limits.** One validation runs per owner at a time, and eight run across the installation. A refused validation returns `429 rate_limited`.

The profile fields, key and header rules, reason codes and the private-network setting are in [ai-profiles.md](ai-profiles.md). The fields are described in [ai-profiles.md](ai-profiles.md#fields). The `credential_source` and `model_source` fields are part of the AI profile body.

## ChatGPT account

These routes use the browser session. Each mutation also needs the `X-CSRF-Token` header. They act only on the caller's own ChatGPT connection, and handled errors use the same error envelope as the AI profile routes. The sign-in flow, reconnect and disconnect rules are in [ai-profiles.md](ai-profiles.md#chatgpt-account-sign-in-with-chatgpt).

- **`GET /api/v1/chatgpt-connection`** returns `status` (`not_connected`, `connected`, `reauth_required`, `plan_usage_disabled` or `disconnected`), `email`, `connected_at`, `access_expires_at` and `plan_usage_enabled`.
- **`POST .../authorize`** takes `{}` and returns `201` with `authorization_url`, `redirect_uri` and `expires_at`. The redirect is `http://127.0.0.1:1455/auth/callback`. It returns `429 rate_limited` when five sign-ins are already waiting for the owner.
- **`POST .../callback`** takes `{"callback_url": "..."}`, the full address the browser showed after approval. It returns `200` with the connection.
  - An invalid callback returns `400 invalid_input` with the fixed message "The pasted ChatGPT link is not valid for this sign-in. Start again and paste the full link from the browser." This covers a malformed or mismatched address, an unknown, expired or used sign-in, an invalid identity token, and `access_denied`.
  - A different ChatGPT account returns `409 conflict` with "This is a different ChatGPT account. Disconnect first to switch accounts." After a disconnect, the next sign-in may complete with any account.
  - A provider that cannot be reached returns `503 unavailable` with "ChatGPT could not be reached. Try again shortly."
  - A provider that rejects this server's client returns `503 unavailable` with "ChatGPT sign-in is not configured correctly on this server."
  - When the server cannot store credentials (for example, no master key), it returns `503 unavailable` with "CallHarbor cannot store credentials right now. Check the server's master key configuration."
  - Any failure after the sign-in is consumed requires a new sign-in.
- **`DELETE /api/v1/chatgpt-connection`** returns `200` with `connection` and `remote_revocation` (`confirmed`, `unconfirmed` or `not_needed`).
- **`GET .../models`** returns `200` with `models` (each `id` and `display_name`), `fetched_at` and `voice_capability: "unverified"`.
  - It returns `409 conflict` when the owner is not connected or must sign in again.
  - A provider refusal on this list moves the saved sign-in to `reauth_required` in the same step, so the status never shows connected with a dead token.
  - It returns `503 unavailable` with "ChatGPT could not be reached. Try again shortly." when the provider fails or rejects this server's ChatGPT client.

Errors use the fixed messages above. They never include provider text, input echoes or tokens.

Each action writes one audit row:

- `chatgpt_connection.authorize` when a sign-in starts.
- `chatgpt_connection.connect` when it finishes. The outcome is `success`, or `failed` with a fixed reason such as `invalid_callback`.
- `chatgpt_connection.disconnect`, with `remote_revocation` in its detail.

## Telephony profiles

Every telephony route needs a valid session. Each write also needs the session's CSRF token in the `X-CSRF-Token` header. A missing or wrong token returns `403 forbidden`.

- **Secrets are write-only.** `api_key` and the optional `webhook_public_key` are accepted on create and replace. No response, log line or error contains them.
  - On replace, an omitted `api_key` keeps the stored key.
  - On replace, an omitted or empty `webhook_public_key` keeps the stored key. JSON `null` removes it.
  - `null` is refused on create.
- **Connection application.** `connection_id` is required on create and replace, at most 128 bytes. Calls dial through this Call Control application, so a profile without one cannot place a call. A profile saved before this field became required has no `connection_id`. Its validation fails with `application_not_found` until it is replaced. The owner sees `connection_id`. A granted user does not.
- **Request bodies are one JSON value.** Anything after the value, including a second value or a stray bracket, returns `400 invalid_input`.
- **Access.** A profile is visible to its owner and to users it was granted to. Anyone else gets `404`, so the existence of another user's profile is not revealed.
- **Grants are admin-only.** Only an administrator who owns the profile may list, grant or revoke. A non-administrator gets `403` on every grant route, including the owner's.
- **Validation** checks the stored key, the Call Control application named by `connection_id`, and the caller number. It sends `GET` requests only and never places a call. The application must have `webhook_api_version` `"2"`. Any other value fails with `webhook_api_version_unsupported` (see [calls-telnyx.md](calls-telnyx.md#5-validate-the-profile)).
- **Result.** The result is stored as `connectivity_status` (`verified` or `failed`) with a fixed `connectivity_reason` code. The reason codes are `invalid_credentials`, `application_not_found`, `application_inactive`, `webhook_api_version_unsupported`, `number_not_found`, `number_inactive`, `number_not_on_application`, `provider_unreachable` and `secrets_unavailable`. Provider text is never returned.
- **Changes reset validation.** Updating any field sets `connectivity_status` back to `unknown`. A validation that finishes after the profile was changed is refused with `409 conflict` (`telephony profile changed during validation`). It does not overwrite the stored result. The audit log records the attempt as `failed` with the detail `changed_during_validation`. Validate again.
- **Deletes** are refused with `409 conflict` while calls reference the profile.
- **Secrets unavailable.** When the master key is not configured, a create or replace that needs to store a secret returns `503` with the envelope code `internal` and the message `secrets unavailable`, not the code `unavailable`. The OpenAPI document lists this `503` response on both operations. Nothing is persisted on that path.
- **Schemas.** `PUT` uses `TelephonyProfileUpdate`, in which `api_key` is optional. `POST` uses `TelephonyProfileWrite`, in which `api_key` is required.

## Placing calls

`POST /api/v1/calls` takes a JSON body with `profile_id`, `to` (E.164), `objective`, and optional `recipient`, `language`, `context`, `instructions`, `constraints`, `fallbacks`, `success_criteria`, `max_duration_seconds` (1 to 7200, default 600) and `record`. Unknown fields are rejected. The body is capped at 300 KiB. It needs the session cookie, the CSRF token and an `Idempotency-Key` header (see [Idempotency](#idempotency)).

It returns `202` with `{"call_id", "status", "created_at"}`. The dial happens later, in the call worker, so a new call has the status `queued`. A replay returns the call's current status and its original `created_at`. Poll `GET /api/v1/calls/{call_id}` for progress.

Refusals and their codes:

| Code | When |
| --- | --- |
| `invalid_input` (400) | Malformed JSON, a missing `Idempotency-Key`, or a field out of range |
| `invalid_input` (400), reason `brief_too_large` | The rendered brief, or the full session instructions including the AI profile's instructions, is over `CALLHARBOR_MAX_CALL_BRIEF_BYTES`. The brief is never truncated. The message names the setting. |
| `conflict` (409), reason `ai_profile_required` | The caller owns no AI profile and none is granted |
| `conflict` (409), reason `ai_profile_ambiguous` | Several AI profiles are usable and no default settles the choice. No request field selects one. See [Default and the call path](ai-profiles.md#default-and-the-call-path). |
| `not_found` (404) | Unknown or ungranted telephony profile. The response is the same in both cases. |
| `conflict` (409), reason `telephony_not_verified`, `telephony_connection_missing` or `telephony_webhook_key_missing` | The telephony profile is not ready. Validate it first. |
| `unavailable` (503), reason `calls_unavailable` | The call worker is not running (see below). No row is written. |
| `forbidden` (403), reason `destination_denied`, `destination_not_allowed` or `cost_limit_exceeded` | The destination is denied or not in the allow list, or the estimate is over the per-call cost limit. No row is written. |
| `invalid_input` (400), reason `max_duration_exceeds_policy` | An explicit `max_duration_seconds` is above the effective policy maximum. No row is written. |
| `conflict` (409), reason `cost_unavailable`, `concurrency_limit` or `global_concurrency_limit` | A cost limit has no estimate rate, or a capacity limit is reached. No row is written. |
| `rate_limited` (429), reason `rate_limited` | The user has placed the maximum calls for the hour. No row is written. |

Where a reason is listed, the message starts with it, then a colon and a short explanation. The full list, and the setting behind each, is in the [calls and Telnyx setup guide](calls-telnyx.md#refusals).

`calls_unavailable` means the server is missing `CALLHARBOR_PUBLIC_URL` or the master key. The worker runs only when both are set, so the server refuses calls instead of queuing them. At startup the log says `calls are disabled until CALLHARBOR_PUBLIC_URL is set` (info) or `calls are disabled: they need the secrets master key` (warning). See the [calls and Telnyx setup guide](calls-telnyx.md).

## Ending calls

`POST /api/v1/calls/{call_id}/hangup` ends a call. It takes no body and needs the session cookie and the CSRF token.

- The owner may end their own call. An administrator may end any call through this REST route.
- Any other caller gets `404 not_found`. That refusal is audited with outcome `denied` and no owner in it.
- A missing CSRF token gets `403 forbidden` and changes nothing.

The response is `200` with `{"call_id", "technical_status", "task_outcome"}`. It is the state the request leaves the call in:

- A live call reports `ending` until Telnyx confirms the hangup.
- A queued call, which has not been dialed, becomes `failed` without a dial.
- A repeat request returns the current state. For a call still `ending`, it may send the hangup again. Every send carries the same command id, so Telnyx receives one distinct command.

The MCP tool `hangup_call` does the same for the caller's own calls. It needs the `mcp:call` scope. MCP actors are never administrators.

Only a successful hangup and a cross-owner refusal write a `call.hangup` audit row. A missing call (`404`), an invalid `call_id` (`400`), a CSRF refusal (`403`) and, on MCP, a missing scope write none. See the [calls reference](calls-reference.md#emergency-hangup).

The web app's call detail view shows call information only and has no hang-up control. End calls through the REST route or MCP.

## Call policy

Each user's effective call policy combines the installation settings, the global defaults and an administrator's per-user overrides. For a numeric limit, a per-user override replaces the global default, and may be looser than it. The result never exceeds the installation value.

- `GET /api/v1/call-policy` returns the caller's own effective policy.
- The admin routes `GET` and `PUT /api/v1/users/{user_id}/call-policy` return the stored overrides and the effective result for one user.
- A write is refused with `invalid_input` when a value is out of range, and with `forbidden` for a non-administrator.
- Money is a decimal string, never a float.
- The installation settings are read at startup, so a change to them takes effect after a restart.

See the [calls reference](calls-reference.md#per-user-policy) for the setting names.

### Call policy defaults

`GET` and `PUT /api/v1/admin/call-policy-defaults` set global defaults. They apply to every user who has no override of their own. Both routes are administrator-only. `PUT` also needs the CSRF token.

- The body is the same strict JSON as the per-user policy. Unknown fields are refused, and a `null` numeric field inherits.
- A write replaces all of the defaults.
- The response is `{"defaults": {...}, "installation": {...}, "updated_at": "...", "updated_by": "..."}`. `installation` shows the environment policy that caps the defaults, so an administrator can see the ceiling a default cannot pass.
- A refused write is audited as `call_policy_defaults.update` with outcome `denied`. A refused read by a non-administrator is audited as `call_policy_defaults.read` with outcome `denied`.
- A successful write is audited as `call_policy_defaults.update` with outcome `success`, in the same transaction as the write.
- Defaults are read on every call, so a change applies to the next call without a restart.

The precedence is described in [admin.md](admin.md#call-policy-precedence).

## Storage usage

`GET /api/v1/storage` is administrator-only. It returns:

- `database_bytes`: the database file plus its `-wal` and `-shm` files.
- `recordings_bytes` and `recording_files`: the size and count of regular files under the recordings tree.
- `recordings_by_status`: recording rows counted for each of `recording`, `complete`, `partial`, `failed` and `deleted`.
- `retention_policy`: the defaults and maximums, `recording_default_days`, `recording_max_days`, `transcript_default_days`, `transcript_max_days`, `audit_retention_days`, `backup_retention_days` and `sweep_interval_seconds`.
- `last_sweep`: the last retention pass, or `null` before the first pass has finished. It holds `finished_at` and counts such as `recordings_deleted`, `calls_purged`, `staging_dirs_removed` and `errors`.

A non-administrator gets `403`, and an anonymous request gets `401`. The response never includes a filesystem path. The schema is `StorageUsage` in `api/openapi.json`. See [retention.md](retention.md).

## Diagnostics

`GET /api/v1/admin/diagnostics` is administrator-only. It reports the state of the installation in one read:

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

## Administrator content access

Administrators can read another user's call content, but only on purpose. The `/api/v1/admin/...` content routes are `GET` only. They take the same query parameters, paging, `Range` behaviour and response bodies as their owner endpoints.

- `GET /api/v1/admin/users/{user_id}/calls`: one page of the user's calls.
- `GET /api/v1/admin/calls/{call_id}`: one call.
- `GET /api/v1/admin/calls/{call_id}/brief`, `/events`, `/transcript`, `/recording` and `/recording/audio`: the call's content.

Rules that apply to these routes:

- **No implicit browsing.** An administrator reads one named user or one named call. Nothing lists across users.
- **A reason is required.** Every route takes a `reason` query parameter. It is trimmed, must be 3 to 200 characters, and must not contain control characters. A missing or invalid reason is `400 invalid_input`. Nothing is read and no audit row is written.
- **Administrator only.** A session without the administrator role gets `403 forbidden` and a `denied` `admin.content_access` audit row. An anonymous request gets `401`.
- **An unknown call or user is `404 not_found`.** A `denied` row is written with `reason: not_found`. Its target is empty, because the owner is unknown, and the id the administrator asked for is in `resource_id`.
- **The access is recorded before the content is read.** On success an `admin.content_access` row is written with the administrator as actor, the owner as target, the resource type and id, and the detail `{"reason":"...","resource":"call|brief|events|transcript|recording|recording_audio|calls"}`. If that row cannot be written, the request fails with `500 internal` and no content is returned.
- **The read is audited again, as usual.** The content read then writes its normal per-resource row (for example `transcript.read`), with the administrator as actor, role `admin`, and the owner as target.

The owner endpoints are unchanged. An administrator who calls them for another user's call still gets `404`. Administrator access exists only on the `/api/v1/admin/...` routes. It is never a side effect of the administrator role.

**Playback writes two rows per request.** A recording plays by sending several `Range` requests, for example for the first chunk, a seek and the tail. Each request writes an `admin.content_access` success row and a `recording.audio_read` row. Rows are not merged per playback. Count only the `admin.content_access` rows, and read that count as the number of reads, not the number of listens.

**The access log omits the reason.** The request log records the matched route pattern, the status and the duration. It does not record the query string, so the `reason` is not logged. A request that matches no route is logged as `unmatched`. A reverse proxy that logs full URLs would record the reason, so configure it to log paths without query strings.

Successful administrator audit-log reads are not audited, as described under [Audit log](#audit-log). Content access is audited because it is the access itself.

## Identity routes

These routes are outside `/api/v1` and are not in the OpenAPI document. They handle the browser session, the caller's own account and the administrator user list.

- `GET /api/setup`: returns `setup_required`, which is `true` until first-run setup is complete.
- `POST /api/setup`: create the first administrator.
- `POST /api/session`: sign in.
- `GET /api/session`: the signed-in user and the CSRF token.
- `DELETE /api/session`: sign out.
- `GET /api/users`: users (administrator). Includes `active_sessions` and `oauth_connections`. See [User sessions and connections](#user-sessions-and-connections).
- `POST /api/users`: create a user (administrator).
- `GET /api/users/{id}`: one user (the user themselves, or an administrator). Only an administrator sees `active_sessions` and `oauth_connections`.
- `PATCH /api/users/{id}`: change `role` or `active` (administrator). It does not change recording settings.
- `PUT /api/users/{id}/password`: reset a password (administrator).
- `GET` and `PUT /api/preferences/appearance`: the caller's appearance preference.
- `GET` and `PUT /api/preferences/recording`: the caller's recording opt-in. See [Recording opt-in](#recording-opt-in).
- `GET` and `PUT /api/preferences/retention`: the caller's retention windows. See [Retention windows](#retention-windows).

Other routes outside `/api/v1` are described in their own guides: [OIDC sign-in](oidc.md#routes), [connected apps and consent](oauth-mcp-reference.md#connected-apps-and-consent-api) and [API secrets](secrets.md#secret-values-in-the-api).

Failures on the identity routes use the smaller envelope described under [Errors](#errors). A CSRF failure returns `403` with the code `csrf_invalid`. See [CSRF](#csrf).

## Verifying

The route table and the envelope are checked by:

```sh
mise exec -- go test -count=1 ./internal/api/ ./internal/service/
```

The OpenAPI drift tests check the documented routes, the error code enum and the call status enum against the code.
