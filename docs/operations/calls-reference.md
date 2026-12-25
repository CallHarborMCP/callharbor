# Calls reference

This page holds the detail behind [calls-telnyx.md](calls-telnyx.md): the Telnyx
URLs, how per-user policy resolves, how a call ends, restart reconciliation, cost
and the full list of what is not yet verified. Read the setup guide first.

## Telnyx URLs

The server derives these from `CALLHARBOR_PUBLIC_URL`. It sends the call-control
webhook URL with each dial. CallHarbor does not read a webhook URL set on the
Telnyx connection.

| Use | URL |
| --- | --- |
| Call-control webhook, per call | `{PUBLIC_URL}/telnyx/calls/{call_id}/webhook` |
| Media stream, per call | `wss://…/telnyx/calls/{call_id}/media/{token}` (derived from `https`; `http` becomes `ws`) |

The stream token is derived from the master key, not stored. Changing the master
key invalidates every in-flight stream URL, and calls stay unavailable until the
new key is in place.

Telnyx call recording, transcription, answering-machine detection (AMD), AI
assistants and other paid add-ons must stay disabled on the number and the Call
Control application. CallHarbor's dial request carries no add-on fields, and it
records locally only.

## Per-user policy

An administrator sets a user's policy with `PUT /api/v1/users/{user_id}/call-policy`
and reads it with `GET /api/v1/users/{user_id}/call-policy`. A user reads their own
effective policy with `GET /api/v1/call-policy`. Only administrators can write.

A limit resolves in this order: the user's value if set, else the global default
if set, else the installation value. The result is then capped by the installation
value, so a user or default value above the installation limit has no effect.

Deny prefixes from the installation, the defaults and the user all apply. The allow
list is the installation group, if set, plus the user's allow list if it is
non-empty, otherwise the defaults' allow list. A destination must match every group
that applies. See [admin.md](admin.md#call-policy-precedence) for the full rules.

The installation policy is static environment configuration. It does not change on a
policy write, only on a restart. Global defaults are set with
`PUT /api/v1/admin/call-policy-defaults` and take effect on the next call.

The call worker runs only when `CALLHARBOR_PUBLIC_URL` is set **and** the master key
is present. Without the public URL, OAuth and MCP are disabled too. With the URL but
no key, a server with no stored secrets can still start and serve OAuth and MCP.
When the call worker is disabled, `POST /api/v1/calls` returns `503` with reason
`calls_unavailable`, and `make_call` reports the same reason. No call row is written.

## Shutdown

On shutdown the server stops taking new dials, lets an in-flight dial finish up to
`CALLHARBOR_SHUTDOWN_TIMEOUT`, then sends a best-effort hangup for each live leg. A
hangup that fails is logged and does not block shutdown. A dial cut off by shutdown
is recorded as `dial_unconfirmed`, and it is never redialed.

Let `T` be `CALLHARBOR_SHUTDOWN_TIMEOUT` and `B = max(T/3, 5 s)`, the hangup budget.
The worst-case stop sequence takes `T + 5 s + 3B`. That is 35 s at the default 15 s,
and 605 s at the 5 m maximum. At the default, use `docker stop --time 40` or Compose
`stop_grace_period: 40s`. See [docker.md](docker.md).

The shutdown hangup pass covers live calls only. A leg found only after its call was
already failed (for example, a dial whose outcome was unknown) is hung up when its
webhooks arrive, and again on each later event until Telnyx reports the hangup. If
those attempts fail and no further event arrives, Telnyx's `time_limit_secs` is the
backstop. Restart and sweep reconciliation (below) covers the same case in the
server itself.

Dials are serial: one worker places one call at a time, so a slow dial delays the
dials queued behind it. A dial that takes its full ring timeout holds back every
queued call behind it.

## Ending a call from CallHarbor

CallHarbor ends a live call itself in these cases:

| Reason (`outcome_reason_code`) | When |
| --- | --- |
| `max_duration` | The call's `max_duration_seconds` expired. |
| `media_failed` | The AI session failed mid-call: a provider error event, a `live_ws` `session.closed` whose reason is `connection_lost`, `content`, or missing or undocumented, or the Telnyx media stream was lost while the call was still live. |
| `ai_session_closed` | The AI session closed normally while the caller was still connected: a `live_ws` `session.closed` with reason `close_requested`, `remote_hangup`, or `expired`. `realtime_ws` has no close event, so a provider-side socket end is `media_failed`. |
| `voicemail_reported` | The voice model reported voicemail on `realtime_ws` through a completed response, after any message it was asked to leave had played. See the notes below. |
| `caller_silence` | No caller speech and no agent audio for 30 s (`callstream.SilenceTimeout`). |

Notes on the reasons:

- **Media stream loss.** A stream drop, a `streaming.failed` or `streaming.stopped`
  webhook, a failed or unbindable stream, or a fatal stream error frame counts as
  media loss.
- **`voicemail_reported`.** The hangup comes after the audio has been quiet for 2 s
  (`DefaultVoicemailHangupGrace`), or after the 20 s drain cap (`DefaultVoicemailDrainMax`),
  whichever comes first. The cap can cut a longer message. This is the model's own
  report, not a verified voicemail: CallHarbor does not check it against the audio.
  A later usable report with another reason cancels the pending hangup, and so does a
  caller speech onset that does not overlap agent audio. Speech that starts while
  agent audio is audible does not cancel, because it may be echo of the agent's own
  message. A person who answers after a confirmed report is hung up on unless the
  model corrects its report or the caller speaks without overlapping agent audio.
  `live_ws` never uses this reason.
- **`caller_silence`.** The window starts when the caller's last speech ended or when
  the agent's last queued audio finished, whichever is later. If the model or the
  mailbox keeps producing audio, each burst restarts the window, and the call can run
  until `max_duration`. Caller speech is detected by a local energy detector. A caller
  turn that stays open longer than 15 s (`MaxCallerTurn`) is force-ended, and the
  detector is reset. Line noise above the detector's gate reads as caller speech.
  The detector is live-unverified.

When one of these happens, the call moves to `ending` and one `call.ending` event is
recorded. Then CallHarbor sends one best-effort Telnyx hangup for the call's control
id, with the owner's key. The hangup's command id is derived from the call id, so a
retry is the same command.

The call is `ended` only when Telnyx's signed `call.hangup` webhook arrives. If the
hangup request fails, the failure is logged without the key, and the call stays in
`ending`. The dial's `time_limit_secs` is the outer backstop. CallHarbor sends the
per-call cap, clamped to its dial range of 30 to 14400 seconds, so Telnyx ends the
leg even if CallHarbor's hangup never reaches it. The per-call cap is enforced by
CallHarbor, and the Telnyx limit is the outer bound.

A call whose AI session fails before the stream starts is ended the same way.

### Stream loss

Telnyx media streams are dialed with `enable_reconnect=false`, so the first
disconnect ends the stream instead of Telnyx retrying it. A stream that ends while
the leg is still live does not end the call at once. CallHarbor waits
`StreamLossGrace` (3 s) for Telnyx's signed `call.hangup`. When the grace ends and
the call is still live, CallHarbor asks Telnyx for the leg's state with the owner's
key:

- If Telnyx reports the leg gone (`is_alive` false, or not found), CallHarbor sends
  no hangup and ends nothing locally. The call is left to the signed `call.hangup`.
  If none arrives, the overdue sweep ends it at its watchdog deadline, with
  `max_duration`, or with `reconcile_timeout` for an initiating call. It is not ended
  with `media_failed`.
- If the leg is alive, or the status read fails for any other reason (including a
  422, a timeout, or a transport error), CallHarbor ends the call with `media_failed`
  and sends one hangup. The call is ended at once, not left to a sweep.

The status read has a 2 s timeout (`legStatusTimeout`) and is cancelled by shutdown.
A `call.hangup` that arrives in the grace keeps its own outcome, and CallHarbor sends
no further hangup for it. A stream that ends during shutdown is ended by the shutdown
hangup pass, not by this grace.

A stream event alone never marks a call `ended`. Only Telnyx's signed `call.hangup`
does that. A caller who has left, and a leg Telnyx has already ended, are not hung up
again.

Error frames are logged with the call id, code and title only. Codes 100003, 100004
and 100005 (malformed frame, invalid media, rate limit) are logged and the stream
continues. Code 100002 and any unrecognized code are fatal: the stream closes and the
grace above applies.

### Media start-up window

While the AI session is still starting, the stream keeps reading. Caller audio and
DTMF that arrive in that window are held in a short queue of the most recent frames
(`MaxPreReadyFrames`, 10 frames, and at most 6400 bytes) and replayed to the AI in
arrival order once the session is ready. Older frames beyond that bound are dropped.
Dropped frames are never sent to the AI, the recorder or the transcript. When frames
are dropped, or the stream ends before setup completes, the server logs a warning
with the call id and the number of dropped frames. No audio or content is logged.

A stop, a disconnect or a setup failure during the start ends the stream at once. A
setup cancelled by the stream ending is not recorded as an AI failure.

## Emergency hangup

The call's owner can end their own call, through `POST /api/v1/calls/{call_id}/hangup`
or the MCP `hangup_call` tool. An administrator can end any call, but only through
the REST route: MCP actors are never administrators, so the MCP tool ends only the
caller's own calls. The REST route needs a session and the CSRF token, and the MCP
tool needs the `mcp:call` scope. A repeat request is safe: it returns the current
state. For a call still `ending`, it may send the hangup again, with the same command
id each time.

Refusals differ in what they record, so the audit trail is exact:

- A caller who does not own the call and is not an administrator gets `not_found`.
  That refusal writes one `call.hangup` audit row with outcome `denied` and no
  target, so the owner is not revealed.
- A missing call (`not_found`), an invalid `call_id`, a missing scope, and a missing
  or invalid CSRF token are refused before any audit write.
- A successful hangup writes one `call.hangup` row with outcome `success`. Only an
  administrator ending another user's call records that user as the target.

What happens depends on the call's state. A queued call is failed without a dial. A
dial in flight is ended when it returns. A live call's leg is hung up and its AI
session is closed, and the call ends on Telnyx's `call.hangup`.

## Ring timeout

`CALLHARBOR_RING_TIMEOUT_SECONDS` is sent to Telnyx as the dial's `timeout_secs`.
CallHarbor also sends `retry_on_timeout: false`. The pinned Call Control schema
(`api/upstream/telnyx/callcontrol.openapi.json`, the `retry_on_timeout` property, which
defaults to `true`) describes this option. With it off, reaching the timeout ends
the whole dial attempt, and no alternate route is tried. The
`call.hangup` then reports `hangup_cause` `no_answer`, which CallHarbor records as the
`no_answer` reason. The call then ends through the normal hangup path.

## Restart reconciliation

At startup, before the first dial, the server reconciles calls left by the previous
process:

- A call in `initiating`, or in `ending` after a hangup during its dial, with no
  provider id is failed with `dial_unconfirmed`. Its dial may have reached Telnyx
  without an id being recorded. Failing it frees its concurrency slot.
- A call with a provider id that was live (`initiating`, `ringing`, `active` or
  `ending`) has no media session in this process. It is ended with `restart_reconciled`,
  with one hangup for its leg.
- Queued calls are dialed once, after reconciliation.

Recovery is a single startup pass. It is bounded by the global concurrency limit and
by a two-minute budget (`RecoverBudget`) for all of its hangups. Each hangup also has
a 30-second client timeout. A hangup past the budget still ends the database leg, and
its Telnyx hangup is left to the sweep.

The sweep then runs on each worker tick (the worker wakes every 5 seconds and on
demand) and handles calls the startup pass could not settle:

| Constant | Value | Meaning |
| --- | --- | --- |
| Retry interval | 60 s | Minimum time between hangup attempts on one call. |
| Grace | 60 s | Added to the ring timeout before a call is treated as overdue. |
| Max attempts | 5 | Hangup attempts after which a call may be ended as `reconcile_expired`. That happens only once its expiry deadline has also passed. Until then the hangup is still resent. |
| Restart budget | 2 min | Time limit for the startup hangups as a whole. |

An `ending` call is checked against Telnyx's `GET /v2/calls/{id}`. Only two answers
end the call as not alive: `is_alive` false, or 404. The call then keeps the reason
it already had, such as `hangup_requested`. Only the startup pass writes
`restart_reconciled` for a call it ends. The 404 answer is not documented for this
endpoint, and the status retention period is not checked against live Telnyx. Both
are listed as unverified below.

Every other answer is unknown, including every 422. For an unknown answer, or a leg
Telnyx reports alive, the same hangup command is resent and the attempt is recorded,
and the call stays `ending`.

A ringing or active call past its time limit plus ring timeout and grace ends with
`max_duration`. An initiating call past the ring timeout and grace ends with
`reconcile_timeout`. A call that has used its max attempts and is also past its
expiry deadline ends with `reconcile_expired`.

These constants are fixed in code. They are not configuration.

The deadlines are measured from the call's dial anchor, `dialed_at`. It is the time
CallHarbor first recorded the call's provider control id. It is never the time the
call was created, because a queued call can wait a long time before it is dialed. For
calls recorded before this version, the anchor is the row's `updated_at`. A call that
waited in the queue is therefore not overdue because of that wait.

The expiry deadline is the anchor plus the ring timeout, the clamped time limit and
the grace. Each part covers one delay:

- The ring timeout covers the answer delay. With `retry_on_timeout` off, the dial
  ends at the timeout, so the leg is answered within it. This is the documented
  behaviour of the dial, not a measured one.
- The time limit covers the leg itself. The ring timeout is added to allow for the
  answer.
- The grace covers the delay before the stream is set up.

The overdue watchdog, the orphan sweep and `reconcile_expired` all use this anchor.
Telnyx's time limit also ends the leg at the latest, whatever CallHarbor does.

The orphan sweep covers only terminal calls whose deadline has not passed. A terminal
call from before the hangup markers existed, whose deadline is past, gets no further
hangup.

## Cost

A call's cost is shown in `details.cost`:

| `status` | Meaning | `source` |
| --- | --- | --- |
| `known` | Telnyx reported the charge in a signed `call.cost` event. | `provider` |
| `estimated` | No provider charge yet. The operator's rate times the call's duration. | `estimate` |
| `unavailable` | Neither exists. `amount`, `currency` and `source` are null. | null |

`amount` is a decimal string, never a float. A known cost wins over an estimate. A
provider error report does not make the cost known, so the estimate still shows. A
`call.cost` with parts in more than one currency is stored as having no amount, so
the cost is `unavailable` rather than a guessed sum.

A `call.cost` event is recorded whenever it binds to the call, in any state. Cost is
not a state transition, so a cost that arrives before `call.hangup` (reordered
delivery) is stored, and the call's state does not change. A cost for a call that was
never dialed is refused permanently with `200` and stores nothing. A cost whose
control id belongs to another leg is refused and not stored. A second, different cost
for a call that already has one is refused too, so the first stands. A redelivery of
the same event writes nothing new.

Provider costs need `call_cost_in_webhooks` enabled on the Telnyx Call Control
application. Without it, CallHarbor never receives `call.cost`, and calls show their
estimate or `unavailable`.

Estimates come only from `CALLHARBOR_CALL_COST_ESTIMATE_PER_MINUTE`. CallHarbor has no
built-in tariff, so an estimate is only as accurate as the rate the operator sets. An
estimate is never presented as a provider charge.

## Rollback past migrations 0007 and 0009

No operator command runs a down-migration. `MigrateDown` is called only by tests.
To go back to an earlier version, follow the restore procedure in
[backup-restore.md](backup-restore.md#rollback). The notes below say what the
down scripts drop. They are not a procedure.

Migration `0007_call_telephony_grants` lets a grantee's call reference the owner's
telephony profile. Its down script restores the owner-only foreign key. The down
script fails with a foreign key violation while any call uses a profile granted to a
user other than the call's owner. The retention sweep is the only code that calls
`PurgeCall`, and no operator command or route exposes it.

Migration `0009_call_safety` adds the per-user call policy, the cost columns and the
hangup markers. Its down script drops:

- **Per-user policies.** The `user_call_policies` table. Installation policy from the
  environment still applies, but per-user values cannot be recovered.
- **Cost data.** The estimate and provider cost columns. Calls are kept.
- **Hangup markers.** The restart and sweep state for in-flight hangups.

## What is not yet verified

Be clear about these when relying on calls in production:

- **Ringing is inferred.** The server marks a call `ringing` from Telnyx's
  `call.initiated` event. Telnyx's `call.ringing` event is not used. This is not yet
  checked against live Telnyx behaviour.
- **Instruction ordering is proven against fakes only.** The tests show the
  instructions reach the AI provider before any caller audio. Real providers have not
  been tested for this ordering.
- **Recording is two-party and timing is estimated.** `record_effective` is set only
  when the call requested recording and the owner has opted in. The agent channel's
  timing is estimated from a model of the playout queue, not from confirmed playout,
  so agent audio can sit a little off its true position. Live Telnyx has not been used
  to verify the recording path.
- **Local hangup is verified against fakes only.** The hangup request, its command id,
  and the `ending` to `ended` path are tested against the fake Telnyx. Whether live
  Telnyx ends the leg as expected is unverified.
- **Call status lookup is unverified.** Restart and sweep reconciliation read
  `GET /v2/calls/{id}`. The server treats `is_alive` false and 404 as "leg not alive".
  Every 422 and other error is unknown, and the hangup is resent. The 404 reading is
  not documented for this endpoint, and the 10-minute status retention is not checked
  against live Telnyx. A wrong reading could end a live leg early or keep a dead one
  in `ending`.
- **`retry_on_timeout` is unverified live.** CallHarbor sends `retry_on_timeout: false`
  and expects the ring timeout to end the dial with `no_answer`. The official schema
  documents this, but live Telnyx has not been observed to do it.
- **`call.cost` delivery is unverified.** Until a live call confirms the event arrives
  and carries the fields CallHarbor reads, costs show as estimated or unavailable.
- **Ring timeout and the dial timeout are unverified live.** Whether Telnyx releases
  the leg at exactly the configured point has not been observed.
- **Stream start-up behaviour is unverified live.** Whether real Telnyx tolerates the
  start-up window, how it treats a media socket that is slow to answer pings, and how
  many caller frames it sends before the AI session is ready are unknown. The
  responsiveness during a slow AI handshake is shown only with an emulator that holds
  the handshake for 6 s.
- **No live Telnyx or AI calls have been made.** All automated tests use in-process
  fakes. Behaviour against real Telnyx and real AI providers is unverified.
