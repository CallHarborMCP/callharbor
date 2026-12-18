# Calls and Telnyx setup

This guide covers what an operator must set for outbound calls, what the server
refuses when it is missing, and how to roll back safely. The REST contract is in
[api.md](api.md#placing-calls). The MCP `make_call` tool is in
`api/mcp/tools.json`.

## Required settings

| Setting | Required | Purpose |
| --- | --- | --- |
| `CALLHARBOR_PUBLIC_URL` | Yes | The public origin Telnyx calls back. Must be `https` in production. |
| `CALLHARBOR_MASTER_KEY` or `CALLHARBOR_MASTER_KEY_FILE` | Yes | Secrets key. Stored Telnyx keys, including the webhook public key, are encrypted with it. Stream URL tokens are derived from it. |
| `CALLHARBOR_MAX_CALL_BRIEF_BYTES` | No | Limit on the canonical brief, default 32 KiB, bounds 1 KiB to 256 KiB. A larger brief is refused with `brief_too_large`. |

### Call safety settings

These are installation-wide limits. They are read once at startup, so a change
takes effect after a restart. Per-user settings (below) can only tighten them.

| Setting | Default | Purpose |
| --- | --- | --- |
| `CALLHARBOR_CALL_ALLOW_PREFIXES` | unset (all allowed) | Comma-separated E.164 prefixes. When set, a destination must match one. |
| `CALLHARBOR_CALL_DENY_PREFIXES` | unset | Comma-separated E.164 prefixes that are always refused. Deny wins over allow. |
| `CALLHARBOR_MAX_CONCURRENT_CALLS` | `10` (1 to 1000) | Installation-wide limit on non-terminal calls: queued, initiating, ringing, active and ending. |
| `CALLHARBOR_USER_MAX_CONCURRENT_CALLS` | `3` (1 to 1000) | Default per-user limit on non-terminal calls. |
| `CALLHARBOR_USER_MAX_CALLS_PER_HOUR` | `30` (1 to 10000) | Default per-user limit on calls created in the last hour. |
| `CALLHARBOR_MAX_CALL_DURATION_SECONDS` | `7200` (30 to 7200) | Installation maximum for `max_duration_seconds`. |
| `CALLHARBOR_RING_TIMEOUT_SECONDS` | `30` (5 to 600) | How long Telnyx waits for the callee to answer before the dial ends. Sent as the dial's `timeout_secs`, with `retry_on_timeout` off. |
| `CALLHARBOR_MAX_CALL_COST` | unset (no cost limit) | Optional per-call cost limit as a decimal, such as `1.50`. |
| `CALLHARBOR_CALL_COST_ESTIMATE_PER_MINUTE` | unset | Optional operator-supplied rate, as a decimal, used only for cost estimates. CallHarbor has no built-in tariff. |
| `CALLHARBOR_CALL_COST_CURRENCY` | unset | ISO 4217 code (three uppercase letters). Required when either cost setting is set. |

Limits count database rows, so a call that ends frees its slot as soon as its
state is terminal. The concurrency and rate checks run in the same transaction
that writes the call, so they cannot be raced past.

A cost limit with no estimate rate fails closed: the call is refused with
`cost_unavailable`, because its cost cannot be checked. Without a cost limit, a
configured rate is recorded as an estimate and no rate means the cost is
unavailable. The call is still placed.

### Refusals

A refused call writes no call row. Its error code is one of the envelope codes
(`forbidden`, `invalid_input`, `conflict` or `rate_limited`), and the message
begins with one stable reason code, followed by a colon and a short explanation,
so clients can match on the prefix. Messages never contain full phone numbers or
keys. The [API guide](api.md#placing-calls) lists the HTTP status for each.

| Reason code | Meaning |
| --- | --- |
| `destination_denied` | The destination matches a deny prefix, or the user's deny list. |
| `destination_not_allowed` | An allow list is set and the destination matches none of its prefixes. |
| `max_duration_exceeds_policy` | An explicit `max_duration_seconds` is above the effective policy maximum. An omitted duration uses the effective maximum instead. |
| `cost_unavailable` | A cost limit is set but no estimate rate exists, so the cost cannot be checked. |
| `cost_limit_exceeded` | The estimate is above the per-call cost limit. |
| `concurrency_limit` | The user already has the maximum number of non-terminal calls. |
| `global_concurrency_limit` | The installation already has the maximum number of non-terminal calls. |
| `rate_limited` | The user has placed the maximum number of calls in the last hour. |

The worker can also refuse a queued call at dial time with `policy_unavailable`.
That is a fail-closed check: if the policy cannot be read, the call is failed
without a dial.

### Per-user policy

An administrator sets a user's policy with `PUT /api/v1/users/{user_id}/call-policy`
and reads it with `GET /api/v1/users/{user_id}/call-policy`. A user reads their own
effective policy with `GET /api/v1/call-policy`. Only administrators can write.

A limit resolves in this order: the user's value if set, else the global default
if set, else the installation value. The result is then capped by the installation
value, so a user or default value above the installation limit has no effect. Deny
prefixes from the installation, the defaults and the user all apply. The allow
list is the installation group, if set, plus the user's allow list if it is
non-empty, otherwise the defaults' allow list. The installation policy is static
environment configuration: it does not change on a policy write, only on a restart.
Global defaults are set with `PUT /api/v1/admin/call-policy-defaults` and take
effect on the next call. See [admin.md](admin.md#call-policy-precedence).

The call worker runs only when `CALLHARBOR_PUBLIC_URL` is set **and** the master
key is present. Without the public URL, OAuth and MCP are disabled too. With the
URL but no key, a server with no stored secrets can still start and serve OAuth
and MCP. When the call worker is disabled, `POST /api/v1/calls` returns `503`
with reason `calls_unavailable`; `make_call`, if reachable, reports the same
reason. No call row is written.
At startup the log says `calls are disabled until CALLHARBOR_PUBLIC_URL is set`
or `calls are disabled: they need the secrets master key`.

## Configure Telnyx and a user profile

Before configuring CallHarbor, have a Telnyx account with an outbound-enabled phone number (caller ID/DID), a Call Control application/connection for that number, an API key with the required Call Control access, and the account's webhook Ed25519 public verification key. Create the connection/application in the Telnyx portal, associate the outbound number, and keep Telnyx's optional AI, STT, TTS, AMD and cloud recording features disabled. CallHarbor supplies the per-call callback and media-stream URLs; the public origin must already be reachable over HTTPS/WSS through the reverse proxy.

In CallHarbor, sign in as the user who will own the calls and open **AI profiles**. In the **Telnyx profiles** section, create a profile with its name, Telnyx API key, connection ID, webhook public key and caller number, save it, and run **Validate connection**. Also create/select an outbound voice profile in the AI profiles section and choose its protocol explicitly. Keep the API key private; CallHarbor does not show saved secrets again. The profile's `connection_id` and webhook key are required for calls. A user can use an administrator-shared profile only after an administrator explicitly grants it.

The Call Control application must use webhook API version v2: in the Telnyx portal, set **Webhook API Version** to **API v2** (API field `webhook_api_version: "2"`). CallHarbor parses only the v2 webhook format. Telnyx's default is v1, so an application that was never changed fails validation with `webhook_api_version_unsupported`. Validation reads this setting and never changes it; set it in Telnyx, then validate again. Legacy v1 webhooks are not supported.

The validation action contacts the configured Telnyx API to check the connection/application and sends no call/dial request. Use it only when you intend to contact the configured provider; automated tests use a simulator, not the live Telnyx API. Validation is not a test call. Keep the profile `verified` before attempting a call.

## Telnyx URLs

The server derives these from `CALLHARBOR_PUBLIC_URL` and sends the call-control webhook URL with each dial. CallHarbor does not read a webhook URL set on the Telnyx connection. Configure nothing else in Telnyx beyond the connection. Telnyx call recording,
transcription, answering-machine detection (AMD), AI assistants and other paid
add-ons must stay disabled on the number and the Call Control application.
CallHarbor never enables them and records locally only.

| Use | URL |
| --- | --- |
| Call-control webhook, per call | `{PUBLIC_URL}/telnyx/calls/{call_id}/webhook` |
| Media stream, per call | `wss://…/telnyx/calls/{call_id}/media/{token}` (derived from `https`; `http` becomes `ws`) |

The stream token is derived from the master key, not stored. Changing
`CALLHARBOR_MASTER_KEY` or `_FILE` invalidates every in-flight stream URL and
disables calls until the new key is in place.

## Telephony profile readiness

A new call needs a telephony profile that is:

1. `connectivity_status` `verified` (run `POST /api/v1/telephony-profiles/{id}/validate`),
2. with a `connection_id`, and
3. with a `webhook_public_key`.

Otherwise the call is refused with `telephony_not_verified`,
`telephony_connection_missing` or `telephony_webhook_key_missing`.

The webhook public key is stored encrypted with the master key, not derived from
it, and it is resolved from the telephony profile owner's secrets, not the
grantee's. Each dial sends its own per-call webhook URL (see
[Telnyx URLs](#telnyx-urls)), so CallHarbor does not read a webhook URL configured
in the Telnyx portal. Whether Telnyx applies that per-dial URL when a connection
also has one is not verified against live Telnyx.

## Grants

An administrator who owns a telephony profile can grant a user use of it. The
grant does not expose the owner's key, which is used for dialing and shutdown
hangup. Voice profile selection is separate: the server resolves the caller's
default or sole owned profile, or selects among administrator-granted profiles
when the caller owns none. See [AI profile selection](ai-profiles.md#default-and-the-call-path).

## Shutdown

On shutdown the server stops taking new dials, lets an in-flight dial finish up
to `CALLHARBOR_SHUTDOWN_TIMEOUT`, then sends a best-effort hangup for each live
leg. A hangup that fails is logged and does not block shutdown. A dial cut off by
shutdown is recorded as `dial_unconfirmed`, never redialed.

The shutdown hangup pass covers live calls only. A leg found only after its call
was already failed (for example, a dial whose outcome was unknown) is hung up when
its webhooks arrive, and again on each later event until Telnyx reports the
hangup. If those attempts fail and no further event arrives, Telnyx's
`time_limit_secs` is the backstop. Restart and sweep reconciliation (below) covers
the same case in the server itself.

The container's stop grace period must cover the worst-case shutdown sequence.
With `T` set to `CALLHARBOR_SHUTDOWN_TIMEOUT` and `B = max(T/3, 5 s)`, the sum
is `T + 5 s + 3B`: 35 s at the default 15 s, and 605 s at the 5 m maximum. At
the default, use `docker stop --time 40` or Compose `stop_grace_period: 40s`.
See `docs/operations/docker.md`.

Dials are serial: one worker places one call at a time, so a slow dial delays
the dials queued behind it. Head-of-line blocking is not addressed: a dial that
takes its full ring timeout holds back every queued call behind it.

## Ending a call from CallHarbor

CallHarbor ends a live call itself in five cases:

| Reason (`outcome_reason_code`) | When |
| --- | --- |
| `max_duration` | The call's `max_duration_seconds` expired. |
| `media_failed` | The AI session failed mid-call: a provider error event, a `live_ws` `session.closed` whose reason is `connection_lost`, `content`, or missing or undocumented, or the Telnyx media stream was lost while the call was still live (a stream drop, a `streaming.failed` or `streaming.stopped` webhook, a failed or unbindable stream, or a fatal stream error frame). |
| `ai_session_closed` | The AI session closed normally while the caller was still connected: a `live_ws` `session.closed` with reason `close_requested`, `remote_hangup`, or `expired` (the provider's session duration limit). The logged close reason tells `expired` apart from the others. `realtime_ws` has no close event, so a provider-side socket end is `media_failed`. |
| `voicemail_reported` | The voice model reported voicemail on `realtime_ws` through a completed response, after any message it was asked to leave had played. The hangup comes after the audio has been quiet for 2 s, or after the 20 s drain cap, whichever comes first, and the cap can cut a longer message. This is the model's own report, not a verified voicemail: CallHarbor does not check it against the audio. CallHarbor ends the call through the same graceful stop as `caller_silence`. A later usable report with another reason cancels the pending hangup, and so does a caller speech onset that does not overlap agent audio. Speech that starts while agent audio is audible does not cancel, because it may be echo of the agent's own message. The model's own replies do not cancel it. A false cancel leaves the call to `caller_silence` or `max_duration`, which is safe. A person who answers after a confirmed report is hung up on unless the model corrects its report or the caller speaks without overlapping agent audio. Silence takes precedence: a `caller_silence` stop is recorded instead. `live_ws` never uses this reason; a voicemail call on `live_ws` ends as `caller_silence`, if the model is instructed to stop speaking and does (live-unverified). |
| `caller_silence` | No caller speech and no agent audio for `callstream.SilenceTimeout` (30 s). The window starts when the caller's last speech ended or when the agent's last queued audio finished, whichever is later, so a long agent reply does not count toward it, and a pause after a reply is measured from the reply's end. CallHarbor closes the AI session and hangs up the leg. On `live_ws` a voicemail greeting followed by silence also ends here, since there is no voicemail end; the reason records silence, not a voicemail. If the model or the mailbox keeps producing audio, each burst restarts the window and the call can run until `max_duration`. Caller speech is detected by a local energy detector. Line noise that stays above the detector's gate reads as caller speech. A caller turn that stays open longer than 15 s (`MaxCallerTurn`) is force-ended and the detector is reset. Noise that falls below the gate does not count as speech, so once it is quiet the silence window runs and this reason can fire. A steady line that stays above the gate keeps the turn open, so `caller_silence` does not fire while the turn is open. When the 15 s bound force-ends the turn, the detector is reset and can re-arm on that same line, which holds the call active again. The detector is live-unverified. |

When one of these happens, the call moves to `ending` and one `call.ending`
event is recorded. Then CallHarbor sends one best-effort Telnyx hangup for the
call's control id, with the owner's key. The hangup's command id is derived
from the call id, so a retry is the same command and Telnyx treats it as one.

The call is `ended` only when Telnyx's signed `call.hangup` webhook arrives. If
the hangup request fails, the failure is logged without the key, and the call
stays in `ending`. The Telnyx `time_limit_secs` of the dial is the outer backstop:
it is sent as the cap clamped to CallHarbor's dial range (30 to 14400 seconds; the upstream contract allows up to 43200),
so Telnyx ends the leg even if CallHarbor's hangup never reaches it. Because the
clamp can be larger than the per-call cap, the per-call cap is enforced by
CallHarbor, and the Telnyx limit is the outer bound.

A call whose AI session fails before the stream starts is ended the same way.

Telnyx media streams are dialed with `enable_reconnect=false`, so the first
disconnect ends the stream instead of Telnyx retrying it. A stream that ends
while the leg is still live (a stop frame, an abrupt WebSocket close, a fatal
error frame, or a `streaming.stopped` or `streaming.failed` webhook) does not
end the call at once. CallHarbor waits `StreamLossGrace` (a 3 second timer,
not measured against live Telnyx) for Telnyx's signed `call.hangup`. When the
grace ends and the call is still live, CallHarbor first asks Telnyx for the
leg's state with the owner's key:

- If Telnyx reports the leg gone (`is_alive` false, or not found), CallHarbor
  does not end the call locally and sends no hangup. The call is left to the
  signed `call.hangup`. If none arrives, the call is left for the overdue sweep
  at its watchdog deadline, which ends it with its own reason (`max_duration`,
  or `reconcile_timeout` for an initiating call), not with `media_failed`.
- If the leg is alive, or the status read fails for any other reason (including
  a 422, a timeout, or a transport error), CallHarbor ends the call with
  `media_failed` and sends one hangup, as above. Here the call is ended at once,
  not left to a sweep, so a live leg is never left up on an uncertain answer.

The status read is bounded by a short timeout and is cancelled by shutdown. A
`call.hangup` that arrives in the grace keeps its own outcome, and CallHarbor
sends no further hangup for it. A stream that ends during shutdown is ended by
the shutdown hangup pass, not by this grace.

A stream event alone never marks a call `ended`. Only Telnyx's signed
`call.hangup` does that. A caller who has left, and a leg Telnyx has already
ended, are not hung up again.

Error frames are logged with the call id, code and title only. Codes 100003,
100004 and 100005 (malformed frame, invalid media, rate limit) are logged and
the stream continues. Code 100002 and any unrecognized code are fatal: the
stream closes and the grace above applies.

While the AI session is still starting, the stream keeps reading. Caller audio
and DTMF that arrive in that window are held in a short queue of the most recent
frames (`MaxPreReadyFrames`, 10 frames, about 200 ms of audio at Telnyx's 20 ms
cadence, and at most 6400 bytes) and replayed to the AI in arrival order once the
session is ready. Older frames beyond that bound are dropped. Dropped frames are
never sent to the AI, the recorder or the transcript. Replayed frames are the
same audio the sink would have received live, and they are handled in the same
order. When frames are dropped, or when the stream ends before setup completes,
the server logs a warning with the call id and the number of dropped media and
other frames. No audio or content is logged. A stop, a disconnect or a setup
failure during the start ends the stream at once, and it does not wait for the
AI session to finish starting. A setup cancelled by the stream ending is not
recorded as an AI failure.

The behaviour above is verified by tests against the local fake Telnyx. It is
not yet verified against live Telnyx traffic. The responsiveness of the media
socket during a slow AI handshake is verified with an emulator that holds the
handshake for 6 seconds. Whether real Telnyx tolerates the startup window, how it
treats a media socket that is slow to answer pings, and how many caller frames it
sends before the AI session is ready are live-unverified.

### Emergency hangup

The call's owner can end their own call, through
`POST /api/v1/calls/{call_id}/hangup` or the MCP `hangup_call` tool. An
administrator can end any call, but only through the REST route: MCP actors are
never administrators, so the MCP tool ends only the caller's own calls. The REST
route needs a session and the CSRF token, and the MCP tool needs the `mcp:call`
scope. A repeat request is safe: it returns the current state. For a call still
`ending` it may send the hangup again, with the same command id each time.

Refusals differ in what they record, so the audit trail is exact:

- A caller who does not own the call and is not an administrator gets `not_found`.
  That refusal writes one `call.hangup` audit row with outcome `denied` and no
  target, so the owner is not revealed.
- A missing call (`not_found`), an invalid `call_id`, a missing scope, and a
  missing or invalid CSRF token are refused before any audit write. They write
  no `call.hangup` row.
- A successful hangup writes one `call.hangup` row with outcome `success`. Only an
  administrator ending another user's call records that user as the target.

What happens depends on the call's state. A queued call is failed without a
dial. A dial in flight is ended when it returns. A live call's leg is hung up and
its AI session is closed, and the call ends on Telnyx's `call.hangup`.

### Ring timeout

`CALLHARBOR_RING_TIMEOUT_SECONDS` is sent to Telnyx as the dial's `timeout_secs`.
CallHarbor also sends `retry_on_timeout: false`. Telnyx's default is `true`, which
keeps trying the remaining routing paths after the timeout. With it off, reaching
the timeout ends the whole dial attempt, and no alternate route is tried. The
`call.hangup` then reports `hangup_cause` `no_answer`, which CallHarbor records
as the `no_answer` reason. The call then ends through the normal hangup path.

### Restart reconciliation

At startup, before the first dial, the server reconciles calls left by the
previous process. A call left in `initiating`, or in `ending` after a hangup
during its dial, with no provider id is failed with `dial_unconfirmed`, because
its dial may have reached Telnyx without an id being recorded. Failing it frees
its concurrency slot. A call with
a provider id that was live (`initiating`, `ringing`, `active` or `ending`) has no
media session in this process, so it is ended, with one hangup for its leg. Queued
calls are dialed once, after reconciliation.

Recovery is a single startup pass. It is bounded by the global concurrency limit
and by a two-minute budget for all of its hangups. Each hangup also has a 30-second
client timeout. A hangup past the budget still ends the database leg, and its
Telnyx hangup is left to the sweep below.

A sweep then runs on each worker tick (the worker wakes every 5 seconds and on
demand) and handles calls the startup pass could not settle:

| Constant | Value | Meaning |
| --- | --- | --- |
| Retry interval | 60 s | Minimum time between hangup attempts on one call. |
| Grace | 60 s | Added to each deadline before a call is treated as overdue. |
| Max attempts | 5 | Hangup attempts after which a call may be ended as `reconcile_expired`. That happens only once its expiry deadline has also passed. Until then the hangup is still resent. |
| Restart budget | 2 min | Time limit for the startup hangups as a whole. |

An `ending` call is checked against Telnyx's `GET /v2/calls/{id}`. Only two
answers end the call as not alive: `is_alive` false, or 404. The call then keeps
the reason it already had, such as `hangup_requested`. Only the startup pass
writes `restart_reconciled` for a call it ends. Telnyx keeps the status of an
ended call for 10 minutes, and a live leg always has a status, so an id Telnyx
issued with no status is not a live leg. The 404 answer is not documented for
this endpoint, so it is listed as unverified below.

Every other answer is unknown, and this includes every 422. A 422 is not
documented for this endpoint as a not-alive answer, so it does not show that the
leg hung up. For an unknown answer, or a leg Telnyx reports alive, the same
hangup command is resent and the attempt is recorded, and the call stays
`ending`. The resends are bounded by the max attempts and the expiry deadline
below, so a leg is not given up while it may still be live.

A ringing or active call past its time limit plus ring timeout and grace ends
with `max_duration`. An initiating call past the ring timeout and grace ends with
`reconcile_timeout`. A call that has used its max attempts and is also past its
expiry deadline ends with `reconcile_expired`.

These constants are fixed in code. They are not configuration.

The deadlines are measured from the call's dial anchor, `dialed_at`. It is the
time CallHarbor first recorded the call's provider control id. The control id
may come from the dial's response, a signed webhook, or the media stream start
frame. Each of these arrives after the dial is sent, so this time is no earlier
than the dial. It is never the time the call was created, because a queued call can wait
a long time before it is dialed. For calls recorded before this version, the
anchor is the row's `updated_at`, which is at or after the control id was first
written. A call that waited in the queue is therefore not overdue because of
that wait.

The expiry deadline is the anchor plus the ring timeout, the clamped time limit
(as the dial sends it) and the grace. Each part covers one delay:

- The ring timeout covers the answer delay. With `retry_on_timeout` off, the dial
  ends at the timeout, so the leg is answered within it. This is the documented
  behaviour of the dial, not a measured one.
- The time limit covers the leg itself. Telnyx's documented example ends the leg
  a set number of seconds after it is answered, so the ring timeout is added to
  allow for the answer.
- The grace covers the delay before the stream is set up.

The overdue watchdog, the orphan sweep and `reconcile_expired` all use this
anchor. Because the anchor is no earlier than the dial, the deadline is never
before the leg's real end. None of them stops tracking a leg while it can still
be up. Telnyx's time limit also ends the leg at the latest, whatever CallHarbor
does.

The orphan sweep covers only terminal calls whose deadline has not passed.
A terminal call from before the hangup markers existed, whose deadline is past,
gets no further hangup. A call still inside its window is hung up as before.

### Cost

A call's cost is shown in `details.cost`:

| `status` | Meaning | `source` |
| --- | --- | --- |
| `known` | Telnyx reported the charge in a signed `call.cost` event. | `provider` |
| `estimated` | No provider charge yet. The operator's rate times the call's duration. | `estimate` |
| `unavailable` | Neither exists. `amount`, `currency` and `source` are null. | null |

`amount` is a decimal string, never a float. A known cost wins over an estimate.
A provider error report does not make the cost known, so the estimate still
shows. A `call.cost` with parts in more than one currency is stored as having no
amount, so the cost is `unavailable` rather than a guessed sum.

A `call.cost` event is recorded whenever it binds to the call, in any state. Cost is
not a state transition, so a cost that arrives before `call.hangup` (reordered
delivery) is stored and acknowledged with `200`, and the call's state does not
change. The hangup then ends the call as usual. A cost for a call that was never
dialed is refused permanently with `200` and stores nothing, as a lifecycle event
for that call is.
A cost whose control id belongs to another leg is refused and not stored. A
second, different cost for a call that already has one is refused too, so the
first stands. Both refusals are permanent: Telnyx gets a 200 and does not retry.
A redelivery of the same event writes nothing new.

To receive provider costs, enable `call_cost_in_webhooks` on the Telnyx Call
Control application. Without it, CallHarbor never receives `call.cost`, and
calls show their estimate or `unavailable`.

Estimates come only from `CALLHARBOR_CALL_COST_ESTIMATE_PER_MINUTE`. CallHarbor
has no built-in tariff, so the estimate is only as accurate as the rate the
operator sets. An estimate is never presented as a provider charge.

## Rollback past migration 0007

Migration `0007_call_telephony_grants` lets a grantee's call reference the
owner's telephony profile. Rolling back past 0007 restores the original
owner-only foreign key.

**Before rolling back past 0007, purge every call owned by a grantee that uses a
profile granted to someone else.** The down migration fails with a foreign key
violation while any such call remains.

Today the only purge is the storage function `PurgeCall`, which deletes one call
and its retained data. No operator command or HTTP route exposes it yet, so
removing these calls is not a supported operator step. Until a supported purge
exists, do not roll back past 0007 on an instance that has placed grantee calls.

## Rollback of migration 0009

Migration `0009_call_safety` adds the per-user call policy, the cost columns, and
the hangup markers. Rolling it back, to 0008, drops two things permanently:

- **Per-user policies.** The `user_call_policies` table is dropped, so every
  per-user limit and allowance is lost. Installation policy from the environment
  still applies after a rollback, but the per-user values cannot be recovered.
- **Cost data.** The estimate and provider cost columns are dropped, so recorded
  costs are lost. Calls are kept.

The hangup-marker columns are also dropped, so the restart and sweep state for
in-flight hangups is lost. Roll back only on an instance with no live calls.

## What is not yet verified

Be clear about these when relying on calls in production:

- **Ringing is inferred.** The server marks a call `ringing` from Telnyx's
  `call.initiated` event. This is not yet checked against live Telnyx behavior.
- **Instruction ordering is proven against fakes only.** The tests show the
  instructions reach the AI provider before any caller audio. Real providers have
  not been tested for this ordering.
- **Recording is two-party and timing is estimated.** `record_effective` is set
  only when the call requested recording and the owner has opted in. A request
  without the owner's opt-in is accepted and stored with `record_effective`
  false. The agent channel's timing is estimated from a model of the playout
  queue, not from confirmed playout, so agent audio can sit a little off its
  true position. Live Telnyx has not been used to verify the recording path.
- **Local hangup is verified against fakes only.** The hangup request, its
  command id, and the `ending` to `ended` path are tested against the fake
  Telnyx. Whether live Telnyx ends the leg as expected is unverified.
- **Call status lookup is unverified.** Restart and sweep reconciliation read
  `GET /v2/calls/{id}`. The server treats `is_alive` false and 404 as "leg not
  alive". Every 422 and other error is unknown, and the hangup is resent. The
  404 reading is not documented for this endpoint, and the 10-minute status
  retention is not checked against live Telnyx. A wrong reading could end a live
  leg early or keep a dead one in `ending`.
- **`retry_on_timeout` is unverified live.** CallHarbor sends
  `retry_on_timeout: false` and expects the ring timeout to end the dial with
  `no_answer`. The official schema documents this, but live Telnyx has not been
  observed to do it.
- **`call.cost` delivery is unverified.** Provider costs need
  `call_cost_in_webhooks` enabled on the Call Control application. Until a live
  call confirms the event arrives and carries the fields CallHarbor reads, costs
  show as estimated or unavailable.
- **Ring timeout and the dial timeout are unverified live.** The configured value
  is sent to Telnyx as the dial's timeout. Whether Telnyx releases the leg at
  exactly that point has not been observed.
- **No live Telnyx or AI calls have been made.** All automated tests use
  in-process fakes. Behavior against real Telnyx and real AI providers is
  unverified.
