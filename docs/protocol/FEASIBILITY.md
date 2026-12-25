# Protocol feasibility evidence: Telnyx, Realtime and GPT-Live

This document is the evidence required by `.agents/PROTOCOL_FEASIBILITY.md`. It makes no architecture decisions. Each claim cites a pinned source and links to an executable test. A claim that is not backed by a source or a test is marked **UNVERIFIED**.

Sources were retrieved on 2026-11-23. **No live Telnyx call and no hosted AI request was made.** Live Telnyx compatibility is **not verified**.

## How to reproduce

```bash
mise exec -- go test -race ./internal/audio/... ./internal/telephony/... ./internal/realtime/... ./internal/recording/...
bash scripts/update-telnyx-contract.sh --check   # requires network; part of verify-local.sh --full
```

## Pinned sources

| ID | Source | Pin | License |
|---|---|---|---|
| T-API | https://github.com/team-telnyx/openapi `openapi/spec3.json` | commit `875428ee331503fe563110997bcfa095cc147276`, sha256 `750c74832748d331080b2a53ce96c55e992ab937b1cdd4734ef4b93b21d39c8a` | **No LICENSE file in the repo** (GitHub API `license: null`). We commit only a mechanical subset as an interface contract, with attribution. See risk R1. |
| T-MS | https://developers.telnyx.com/docs/voice/programmable-voice/media-streaming | retrieved 2026-11-23, no version on the page | docs |
| T-WH | https://developers.telnyx.com/docs/development/api-fundamentals/webhooks/receiving-webhooks | same | docs |
| T-GO | https://github.com/team-telnyx/telnyx-go `lib/webhook_verification.go` | `1eadc27ad02db074efeabe6640f622c830fdf36c` | MIT |
| T-NODE | https://github.com/team-telnyx/telnyx-node `src/lib/webhooks.ts` | `8c94bb302f0188dbdc66908df153ac52169363e1` | MIT |
| T-DEMO | https://github.com/team-telnyx/realtime-ai-demo | `a8c52b0faa30b97ef7c5fb2ea648f048f9b44a23` | **No license.** Facts only; no code was copied. |
| T-CLAW | https://github.com/team-telnyx/telnyx-openclaw-voice-call | `5c817de7a7a45222f5837cdb48396c3c7adf5341` | MIT |
| O-RT | https://developers.openai.com/api/reference/resources/realtime/client-events, …/server-events, https://developers.openai.com/api/docs/guides/realtime-conversations, …/realtime-costs | retrieved 2026-11-23 | docs |
| O-LIVE | https://developers.openai.com/api/reference/resources/live/primary-websocket, https://developers.openai.com/api/docs/guides/voice-websockets, …/live-conversations, …/live-delegation, …/live-migration, …/pricing | retrieved 2026-11-23 | docs |
| O-LIVE-CTL | https://developers.openai.com/api/docs/guides/voice-server-controls?api=live, and the `session.thinking.append` / `session.thinking.appended` schema in …/live/primary-websocket | retrieved 2026-12-11 (the primary-websocket page is also in O-LIVE, retrieved 2026-11-23) | docs |
| O-PY | https://github.com/openai/openai-python `src/openai/types/realtime/*`, `src/openai/types/live/*` | `f63f14b34754fa77fc839ac2cf95da3ef42e1f6a` | Apache-2.0 |

## Executable artifacts

| Artifact | What it proves |
|---|---|
| `api/upstream/telnyx/callcontrol.openapi.json` | Mechanical `$ref`-closed subset of T-API: `POST /calls`, `GET /calls/{id}`, hangup, `streaming_start`/`streaming_stop` and 7 webhooks. Regenerate with `scripts/update-telnyx-contract.sh`; `--check` fails on drift. |
| `internal/telephony/telnyx/contract_test.go` | CallHarbor's dial body validates against the official `CallRequest` JSON Schema for PCMU, PCMA and L16/16k. The official schema rejects 7 corrupted variants. The official webhook examples validate against their official schemas and parse. Malformed webhooks are rejected. |
| `internal/telephony/telnyx/signature_test.go` | Ed25519 over `timestamp|rawBody`, as stated in the T-API header description and implemented in T-GO and T-NODE. Covers a deterministic RFC 8032 key vector, raw-body tamper, reordered JSON, timestamp swap, ±300 s skew, ms/signed timestamps, base64url, short signature, the replay cache, and the media handshake signed over the exact `stream_url` including the query. |
| `internal/telephony/telnyx/media_test.go` | Documented `connected/start/media/stop/mark/dtmf/error` frames, string or number numerics, 18 negative frames, and the exact outbound `media/mark/clear` shapes. It also verifies **played audio after an interruption** against an independent playout emulator (`telnyxfake`). |
| `internal/audio/audio_test.go` | G.711 against ITU reference points and a 256-code round trip, L16 endianness, a 60 s chunked resampler with zero drift (8↔16↔24 kHz), RTP 32-bit wrap/loss/reorder, and stereo two-party alignment with gap fill and horizon bound. |
| `internal/realtime/realtimews/*_test.go` | Verbatim O-RT server events, plus beta and GPT-Live events rejected on a GA session. Uses an independent fake server: `?model=` URL, server-first `session.created`, `session.update` → `session.updated`, truncate → `truncated`. Checks the `session.updated` echo against the GA schema: `session.type` is `realtime`, the requested audio formats match (a pcm rate is checked only when echoed), `output_modalities` includes audio when present, `turn_detection` is `server_vad` with `create_response` and `interrupt_response` not false when present, `tools` includes `report_task_outcome` when present, and `tool_choice` is `auto` when present. Absent optional echoes are accepted. Fails closed on any of these, a wrong first event, a GPT-Live endpoint, or an invalid endpoint. A full resolved session with a snapshot model and a minimal conformant echo are both accepted. |
| `internal/realtime/livews/*_test.go` | Verbatim O-LIVE events. `session.start` is byte-identical in shape to the reference example. Uses an independent fake server: no query, client-first `session.start` → `session.started`, audio, both transcripts, client delegation declined without a backend, and `session.close` → `session.closed` usage. `session.started` is checked against the negotiated startup: `session.id` and `model` are required and the model must match exactly, the `audio.format` echo is required and must match, and `delegation` must be absent, null or `client` (a non-object or empty type is rejected). A non-empty `triggers` array is rejected, since it would start a paid Decisions backend. Fails closed on a rewritten model alias, a missing model or audio format, changed format, `responses` or `decisions` delegation, a `session.delegation.created` whose target is not `client` (#212), a Realtime server reply, closed-before-start, and close without `session.closed`. A failed graceful close drops the socket (#213). `session.closed` reasons are classified in the voice engine (#213, emulator-verified, live-unverified). The AI validation probe closes a Live session through the same exchange and reports a missing acknowledgement without failing the profile (#213). The engine declines each client delegation once (#212), with `session.commentary.append` correlated by `delegation_id` (emulator-verified in `TestLiveDelegationDeclinedOnceAndCallContinues`; live-unverified). `session.thinking.append` (#107, interruption note) is checked for shape: `delegation_id` null, constant non-empty content, unique `event_id`, and its `session.thinking.appended` ack ignored. |
| `internal/realtime/realtimews/oob_test.go` | Out-of-band caller transcription (#113), against an independent emulator, including over a real socket: interleaving with a main agent response (audio and agent text only for the main item, exactly one `response.done` for the main response), socket rejection by `error.event_id` (no call error; the next item fails `out_of_band_unsupported` with no second request), two concurrent sessions that keep their own item and response ids, and the verbatim upstream `conversation.item.added`/`.done`, `response.created`, and `response.output_text.*` examples (`testdata/upstream`), where only user `input_audio` items are requested. Request shape (`conversation:"none"`, text only, `item_reference`, two metadata keys, no `transcription`), bounded pending set, timeout, duplicate-item suppression, rejection (`out_of_band_rejected:<code>`, then `out_of_band_unsupported`), terminal statuses, retired responses, and audio from an out-of-band response dropped. Caller text is provisional until the response's completed `response.done`, which emits one final joined in part order; cancelled, incomplete and failed responses keep partial text; a timeout after `output_text.done` still fails. Verified only against this emulator; real endpoint support is UNVERIFIED. |
| `internal/transcript/recorder_test.go` | Out-of-band caller text on `realtime_ws` (model-derived, approximate, with provenance), failure, partial-then-failed, unresolved at close, empty text, local failures with no event id leaving no empty source id, and non-out-of-band caller text ignored. Also transcript fidelity: interrupted agent text is flagged and never trimmed or synthesized, and a one-party or unavailable transcript fails completeness. |

## 1. Telnyx Call Control and webhooks

- **Dial**: `POST /v2/calls` with `connection_id`, `to`, `from`, `command_id` (idempotency, per the `HangupRequest`/`CallRequest` description), `webhook_url`, and `stream_url` plus the bidirectional fields. `time_limit_secs` is capped by CallHarbor at 30..14400; the pinned upstream contract allows up to 43200. `stream_establish_before_call_originate=true` so media is ready before answer. `enable_reconnect=false` and `retry_on_timeout=false` are sent explicitly (Telnyx default for `retry_on_timeout` is `true`). Tested in `TestDialRequestMatchesOfficialSchema`.
- **Webhook signature**: headers `telnyx-signature-ed25519` and `telnyx-timestamp`. T-API: "Ed25519 signature of timestamp|payload". The key is a base64 raw 32-byte Ed25519 key. Telnyx documents no tolerance value. 300 s symmetric matches T-GO and T-NODE (a convention, **not a Telnyx requirement**). Replay protection is a bounded cache of signed-message digests kept for 2× the tolerance. Telnyx publishes no static test vector, so `signature_test.go` uses an RFC 8032 TEST 1 key and an independently reproducible signature.
- **Event order**: Telnyx says ordering is not guaranteed (T-MS l.183). Unknown event types are preserved with `Known=false`, not rejected. The state-machine permutation tests belong to the dependent call-engine work (DEV-9). Its fixtures are the official examples committed here.

## 2. Telnyx bidirectional media WebSocket

| Item | Fact | Evidence |
|---|---|---|
| Handshake auth | Same Ed25519 headers, signed over `timestamp|stream_url` (exact URL including query) | T-MS l.102-111; `TestVerifyMediaHandshakeVector` |
| Inbound frames | `connected`, `start` (has `media_format` and top-level `stream_id`), `media` (`track`, `chunk`, `timestamp` = RTP clock units, base64 payload with no RTP header), `stop`, `mark`, `dtmf`, `error{payload.code}` | T-MS; `TestDocumentedMediaFramesParse` |
| Numerics | Strings in the docs. CallHarbor accepts strings and numbers. | T-MS examples |
| Track values | Docs show the placeholder `"inbound/outbound"`. Wire values are `inbound`/`outbound` per Telnyx demos (**UNVERIFIED on the wire**). Anything else is rejected. | T-MS l.171; R1/X1 in research |
| Request tracks | `stream_track` = `inbound_track` (default) / `outbound_track` / `both_tracks`. These are different from the `media.track` wire values. | T-API `CallRequest` |
| Selected mode | `stream_bidirectional_mode=rtp`, codec = inbound codec, `target_legs=self` | T-API enums. The T-API default is `self`; CallHarbor sends `self` explicitly rather than relying on that default. T-DEMO historically reported that `opposite` targets a non-existent leg on single-leg outbound calls (**EMPIRICAL third-party, UNVERIFIED**). |
| Supported formats | PCMU/8k, PCMA/8k, L16/16k little-endian. G722, OPUS and AMR-WB are valid Telnyx enums but are **rejected** because they are not implemented. | `TestBuildDialRequestRejectsInvalid` |
| Outbound commands | `{"event":"media","media":{"payload":b64}}`, `{"event":"mark","mark":{"name":…}}`, `{"event":"clear"}` | T-MS; `TestOutboundCommandShapes` |
| DTMF | Inbound `dtmf.digit` is a single `0-9*#A-D`. It may arrive out of order (T-MS l.376). | `TestMediaFramesNegative` |
| Errors | 100002–100005 | T-MS l.394-401 |
| Reconnect | Up to 4 attempts, new `connected` + `start`, counters continue, media in the gap is lost | T-MS l.411-435. Behavioural tests belong to DEV-10. |

### Played audio (source of truth)

Telnyx echoes a `mark` after the media queued before it finishes. It **also** echoes a mark immediately when nothing is queued, and returns all queued marks on `clear`. The echo has no field to tell these cases apart (T-MS l.327-358). A mark echo is therefore **not** proof of playback by itself.

CallHarbor's `audio.PlayoutLedger` sends one mark after each media chunk and classifies every echo against its own send history:

- `played`: the echo arrived after real-time playout could have finished and the chunk was not cleared.
- `flushed`: the chunk was cleared.
- `early`: the echo arrived before the audio could have finished. Example: Telnyx dropped the media and echoed immediately.
- missing: no echo within the grace period → `ErrPlayoutTimedOut`.

On `clear`, the elapsed portion of the interrupted chunk is an **estimate** (`PlayedIsEstimate`).

`TestPlayedAudioAfterInterruption` is the measurement. After a barge-in at 330 ms into a 1 s response, the ledger reports 320 ms confirmed and 330 ms estimated. The independent emulator actually played exactly 200+330 ms. The ledger's estimate matches the emulator's played byte count exactly.

`TestEarlyEchoIsNotPlayback` and `TestMissingEchoTimesOut` cover the failure cases.

Whether `outbound_track` includes injected bidirectional audio is **undocumented**, so it is not used.

## 3. Voice protocol capability matrices

Source: `internal/realtime/voice.go`, tested in `TestCapabilityMatrix`.

| Capability | `realtime_ws` (Realtime GA) | `live_ws` (GPT-Live primary WS) |
|---|---|---|
| Connect | `wss://…/v1/realtime?model=M`, `Authorization: Bearer`, no `OpenAI-Beta` | `wss://…/v1/live/sessions`, **no query**, `Authorization: Bearer` |
| Startup | Server sends `session.created` first → client `session.update` → `session.updated` | Client sends `session.start` first (model, instructions, audio, voice, delegation) → `session.started`. No audio before it. |
| Formats | `audio/pcm` 24 kHz only, `audio/pcmu`, `audio/pcma` (8 kHz implied, not stated). Input and output are set separately. | `audio/pcm` 16k or 24k, `audio/pcmu`/`pcma` at 8k. One format for both directions. No server resampling. |
| Telnyx match without resampling | PCMU/PCMA 8k ↔ Telnyx PCMU/PCMA 8k | PCMU/PCMA 8k, or L16 16k ↔ Telnyx L16 16k (LE: **UNVERIFIED**, see R4) |
| Turn detection | `server_vad`/`semantic_vad`, `interrupt_response` | Model-internal. Not configurable. |
| Caller transcript | **Out-of-band `response.create` on the same session** (`conversation:"none"`, `output_modalities:["text"]`, `item_reference` to the caller item, constant transcription instructions, bounded `max_output_tokens`). Never `audio.input.transcription`, which is separately billed. Text is model-derived and approximate, with no word timing. Endpoint support and extra quota use are **UNVERIFIED** against the real endpoint. | `session.input_transcript.delta` is always on, with `start_ms`/`end_ms` (approximate, session-relative). No separate transcription charge is documented (absence of a charge: **UNVERIFIED**). |
| Agent transcript | `response.output_audio_transcript.delta/.done`. No timing. | `session.output_transcript.delta` with `start_ms`/`end_ms` |
| Speech start | Native `input_audio_buffer.speech_started{audio_start_ms,item_id}` (fixture-backed). Used for barge-in. | **None.** The fixture-backed `input_audio_buffer.speech_started` is rejected fail-closed. Barge-in is driven by the local caller-speech detector (`internal/audio/vad.go`, live-unverified). |
| Interruption | Client `conversation.item.truncate{item_id,audio_end_ms}` → `conversation.item.truncated` (no text). CallHarbor sends truncate only for an identified, partly played item. It never sends `response.cancel`. | No truncate or cancel event. The client must stop playout itself: Telnyx `clear`, with the anonymous gate closed until caller speech ends. A reply that starts after a quiet gap of `StaleReplyGap` before that end edge is held and released in order at the end edge (see Limitations, "Early reply before the end edge"). After that end edge, a stale-audio drain (`telnyx.StaleReplyGap`, `telnyx.StaleDrainMax`; live-unverified) keeps dropping unidentified audio while the stream is continuous. After an audible cut the client sends one `session.thinking.append` (`delegation_id` null, constant application text, #107; O-LIVE-CTL). It tells the model the reply was cut and the caller did not hear the rest. This is a context correction, not a retraction: discarded speech stays in context, and the note's effect on the model is live-unverified. The note carries no cut position, so the model is not told which part was heard (Live audio-to-reply attribution is a local estimate). It may repeat heard parts or still assume unheard parts were heard. Agent echo that self-interrupts `live_ws` also sends the note, and its "the caller interrupted you" wording is then wrong. `session.thinking.append` was chosen over `session.instructions.append` because its documented schema describes silent context that does not directly request speech. Whether the note survives context compaction is unverified (optional external validation). |
| DTMF input | Not used on either protocol. Digits are never forwarded to the model and never logged (`DTMFInput` is `Unavailable` on both). | Same as Realtime. |
| Playout events | `output_audio_buffer.*` is WebRTC/SIP only, so unavailable on WS | None |
| Delegation | n/a (realtime_ws declares exactly one function tool, `report_task_outcome` (#64, R19), with no other tools and no delegation) | `session.delegation.created`. The engine declines each client delegation once (#212) with `session.commentary.append` ("unavailable"), correlated by `delegation_id`. A delegation whose target is not `client` fails closed as a protocol error and is never answered. No backend. Emulator-verified; live-unverified. |
| Usage | `response.done.response.usage` (tokens) | `session.usage.updated.usage.seconds` (cumulative). Final value in `session.closed.usage`. |
| Close | Socket close | `session.close` → `session.closed{reason,usage}`. Reasons: `close_requested`, `expired`, `content`, `remote_hangup`, `connection_lost`. CallHarbor treats `close_requested`, `remote_hangup` and `expired` as normal (`expired` is recorded as `ai_session_closed`), and `connection_lost`, `content`, or a missing or undocumented reason as abnormal (`media_failed`). Socket close without `session.closed` means usage is unconfirmed. Classification is emulator-verified; live-unverified. |
| Limits | 60 min session | Instructions ≤16,384 tokens. Startup input ≤128 msgs / 8,192 tokens. Model, voice, format, instructions and delegation type are immutable after start. |

## 4. Transcript fidelity: findings and V1 decisions

1. **Dual-party transcription on `realtime_ws`: implemented as out-of-band model text, endpoint support UNVERIFIED (#113).**
   - The only documented transcription source for caller speech is input transcription. O-RT states it runs on a separate transcription model billed separately ("If enabled, input transcription is billed separately by the Realtime API … uses a different model and rate card"; e.g. `gpt-transcribe` $0.0045/min).
   - `.agents/PRODUCT_SCOPE.md` and `.agents/PROTOCOL_FEASIBILITY.md` §5 forbid silently enabling billable STT.
   - CallHarbor therefore never sets `audio.input.transcription`, and no `transcription` key is sent anywhere.
   - **Implemented candidate (#113):** for each completed caller audio item, the session sends one out-of-band `response.create` on the same Realtime session: `conversation:"none"`, `output_modalities:["text"]`, `input:[{type:"item_reference",id:<item>}]`, a constant transcription instruction, `max_output_tokens` 1024, and `metadata` with only `callharbor_purpose` and `callharbor_item_id`. Its audio and agent transcript events are dropped; its text is caller transcript only. Reference: https://developers.openai.com/cookbook/examples/realtime_out_of_band_transcription. No separately billed API, additional model or Telnyx add-on is used.
   - **What is verified:** only against CallHarbor's independent emulators (`internal/realtime/realtimews/oob_test.go`, `internal/app/call_transcript_test.go`, `internal/voicecall/duplex_test.go`). Real endpoint acceptance, whether the endpoint ignores or rejects the request, and extra quota use for these responses are **UNVERIFIED**. Optional external validation may check them.
   - **If the endpoint rejects or ignores the request:** handled as follows. A rejection is an `error` naming the request's event id; the item fails `out_of_band_rejected:<code>`, and an `invalid_request_error` also marks the endpoint unsupported (later items fail `out_of_band_unsupported`, sending no request). A rate limit or server error fails only its item. An echoed purpose with a non-null `conversation_id` means `conversation: "none"` was ignored: the item fails `conversation_not_none`, the endpoint is unsupported, and the response's events are dropped. Audio from the response fails the item `modalities_ignored`, and CallHarbor sends a targeted `response.cancel` for that response id only. An `error` with no `error.event_id` is attributed only when exactly one request is pending, it has no response id, and `error.param` is empty or starts with `response`; otherwise it is an ordinary call error. In every case the caller turn is flagged and the transcript is `two_party_incomplete`, never presented as complete.
   - **Quality of the text:** model-derived, approximate, flagged `caller_text_model_derived`. Its timing is local receive time (`timing_local_receive`), not provider timing. It is not provider ASR and is never labelled verbatim.
   - At most 8 requests are in flight, and each item is requested once. A request older than 30 s fails with `timeout`, but the check runs only when the next server message is read. On a silent socket a request stays pending until a message arrives or the call ends, when it becomes `caller_transcript_unresolved`. A read-deadline timer is not implemented.
   - A caller turn still pending at close is `caller_transcript_unresolved`, never guessed.
   - The agent's conversational response is not a caller transcript. Caller text that is not out-of-band on an out-of-band call is still discarded and flagged `unexpected_caller_transcription_ignored`.
   - #113: implemented in #120. Real-endpoint acceptance and quota use stay UNVERIFIED as open risk R18; see the #113 section below.
   - **Empty output.** A response that completes with no speech and no text is `caller_text_empty`, a successful empty transcription. It does not make the transcript incomplete by itself, because `recording.Complete` accepts an empty caller entry and the prompt asks for no output when there is no speech. `missing_text` is reserved for non-text output with no text part.
   - **Shutdown.** Out-of-band writes use `context.WithoutCancel` of the read context with a 5 s deadline. coder/websocket v1.8.15 closes the connection when a write context is cancelled, even mid-frame, so a cancelled read must not cut a frame. The write is either completed or fails at the 5 s deadline.
   - **2026-11-26, self-hosted local STT (e.g. whisper.cpp, MIT; Vosk, Apache-2.0).** It is not a paid API, but: (a) `.agents/PRODUCT_SCOPE.md` forbids a mandatory STT/TTS chain, so it could only be opt-in and disclosed, never hidden; (b) accuracy on 8 kHz telephony audio, CPU and latency on the target host, and image/model size (tens of MB to more than 1 GB depending on model) are unmeasured; (c) its output is an estimate and would need its own fidelity label, never `verbatim` or provider-native. Not implemented here. It is excluded by #113 and #114, which allow no dedicated STT model or new transcription backend.
   - **Telnyx transcription** remains a separately priced add-on (STT $0.015/min, https://telnyx.com/pricing/voice-api) and is not used.
   - **Re-checked for #75 (2026-11-26).** No free source was found:
     - `conversation.item.retrieve` returns the stored item. For a user audio item with transcription off, community reports show `"transcript": null` (https://community.openai.com/t/content-transcript-is-null-with-retrieve-event/1251698). The OpenAI reference does not say otherwise. This is community evidence, not a documented guarantee, so retrieve is not used.
   - `live_ws` is not affected: both transcripts are native (`TestSessionLifecycleAndTwoPartyTranscript`, `TestLiveBothPartiesWithProvenance`). Live fragments carry no item ID or turn marker, so CallHarbor groups them into turns on the provider timeline and flags every Live turn `turns_grouped_locally`.
     - **Live agent attribution is local.** Live agent audio has no item ID. Its utterance number advances on each local caller-speech end edge (`internal/audio/vad.go`), and playout is accounted per that number. The attribution of agent text to audio is therefore a local guess, not provider evidence. Every Live agent turn is flagged `playout_attribution_local`, and text with no sent audio is `playout_unconfirmed`, never `not_played`. Live agent text is split on the provider timeline (`start_ms`) only in one case, implemented under #117. A timed delta joins the previous utterance's turn only when a caller fragment started after the delta began and before the current utterance's text, and no caller fragment started between the previous text and the delta. Only one utterance back is considered. If the previous turn has no timed text, the no-separation check passes vacuously for its first adopted delta. That delta makes the previous turn timed, so later deltas that start before the next caller fragment also join it. The bound is one step back, not one delta. Consequence: when the current utterance had audio, it can be left with no text (`agent_transcript_missing`) until its own text arrives. Everything else stays in its utterance. This is a local rule on provider timing, not provider attribution, and it is not verified against a live provider. Fragments are not released per turn: Live turns never settle before close, and every delta's source id is kept for provenance, so the per-call caps (`MaxCallFragments`, `MaxCallSources`, `MaxCallText`) are the memory bound (#117 decision, `transcript.Recorder` doc comment).
2. **Audible agent text after barge-in: no word alignment on either protocol.**
   - Realtime truncation "doesn't provide a truncated transcript" (O-RT realtime-conversations).
   - Live has no truncation, and its `start_ms`/`end_ms` cover whole fragments only.
   - CallHarbor therefore keeps the provider text unmodified and flags it `interrupted_text_includes_unplayed`, with estimated played duration. It never trims by guesswork (`TestAgentEntryFidelity`).
   - A verbatim audible-only agent transcript is **not obtainable** from either protocol. This is a documented limitation, not something inferred.
3. Neither protocol reports playout. Telnyx marks plus the ledger in §2 are the only played-audio evidence.

## 5. Security and network notes

- Webhooks: verify the raw body before parsing, with a 1 MiB body bound, 300 s skew and replay cache. Unknown events are recorded, not trusted for state.
- Media WSS: verify the signature over the exact `stream_url`. Use an unguessable per-call path. `stream_auth_token` delivery is undocumented (R5), so it is not relied upon.
- AI endpoints: `wss` only. Plaintext `ws` is allowed only to loopback emulators. Credentials in URLs are rejected. Live rejects any query.
- Public reachability, reverse proxy and SSRF policy for user-supplied endpoints are deployment concerns owned by later work. They are not proven here.

## 6. Unresolved upstream ambiguities

| # | Ambiguity | Source | Reproduction / handling |
|---|---|---|---|
| R1 | team-telnyx/openapi has no LICENSE | `GET https://api.github.com/repos/team-telnyx/openapi/license` → 404 / `license: null` | Only a mechanical interface subset is committed, with attribution. The owner should confirm that is acceptable. |
| R2 | Mark echo is indistinguishable for played vs. empty-queue vs. cleared, and RTP-mode mark support is not explicit (T-DEMO relies on it, T-CLAW says "Telnyx does not use mark events") | T-MS l.327-358 | Ledger classification and timeout. Unverified against real Telnyx; optional external validation. |
| R3 | `media.track` wire values (`inbound/outbound` placeholder) | T-MS l.171 | Strict `inbound`/`outbound`. Unverified against real Telnyx; optional external validation. |
| R4 | L16 byte order on the WS (T-DEMO reports little-endian, contrary to RFC 3551) | T-DEMO README l.321 | Pinned to LE in the dial format. Unverified against real Telnyx; optional external validation. |
| R5 | How `stream_auth_token` reaches the WS server | T-MS (absent) | Not relied upon. |
| R6 | Whether `outbound_track` includes injected audio | T-MS, T-API | Not used. |
| R7 | `target_legs` for single-leg outbound (`self` in T-DEMO vs `both` in T-CLAW) | T-DEMO `src/telnyx/api.ts` l.46-48 | `self`. Unverified against real Telnyx; optional external validation. |
| R8 | Valid codec × rate combinations: spec enum 8000/16000/22050/24000/48000 vs doc table 8k/16k | T-API `StreamBidirectionalSamplingRate` vs T-MS l.266-273 | Only 8k G.711 and 16k L16 are allowed. |
| R9 | `enable_reconnect` default is on; `AnswerRequest` lacks some stream fields. Upstream T-API at the bumped pin defines `enable_reconnect` (default `true`). | T-API | Sent explicitly as `false` on every dial (#201), so a dropped stream ends at once and CallHarbor ends the still-live call after the grace. Telnyx's live behaviour with `false` is unverified. `retry_on_timeout` (default `true`) is sent explicitly as `false` on every dial (#203), so the ring timeout ends the dial with `no_answer`; this is unverified live. |
| R10 | Realtime truncate deletes "unplayed portion" (guide) vs "server-side text transcript" (reference) | O-RT | CallHarbor never relies on server text after a truncate. |
| R11 | Realtime GA G.711 sample rate not stated in the schema | O-RT, O-PY `realtime_audio_formats.py` | 8 kHz assumed, and verified by `session.updated` echo at runtime. |
| R12 | Live `session.output_audio.delta` example has `start_ms`/`end_ms`, but the schema says they are omitted on the primary WS | O-LIVE | Timing is ignored on audio. |
| R13 | Live `error.code` is a required string in the schema, but the guide mentions `null` codes | O-LIVE live-conversations | Both accepted (test). |
| R14 | Live `usage.seconds` is an integer in the reference, a float in O-PY | O-LIVE, O-PY `session_usage.py` | Parsed as float (test). |
| R15 | Live pre-start error, close codes, max session length, whether output stops immediately on barge-in | O-LIVE (absent) | Fail closed on any non-`session.started` first event. GPT-Live sends no speech-start, truncate or cancel event in the pinned fixtures, so `input_audio_buffer.speech_started` is rejected fail-closed (`livews` negative test). Realtime barge-in sends `conversation.item.truncate` for the cut item (never `response.cancel`); Live sends neither truncate nor cancel, because it has no item identity to truncate. For an audible cut of Live audio, which has no item identity, the engine sends one `session.thinking.append` note (`delegation_id` null) after the cut returns, so after the clear by construction. The model is told the reply was cut and the caller did not hear the rest (#107, O-LIVE-CTL; emulator-verified in `TestDuplexLivePathBargeIn` and `TestInterruptionNoteDecision`, live-unverified). Caller speech is detected locally (`internal/audio/vad.go`): an energy gate with an adaptive noise floor and no echo gate. It is fixture-verified and live-unverified (see "VAD measurements" below). Agent echo that returns above the speech gate reads as caller speech and can self-interrupt `live_ws`; this relies on handset/network echo control. The transport stamps each local speech-start edge with its caller turn number and whether agent audio was audible at that instant, under the same lock that gates agent audio. The engine requests a cut only for an audible start, and the transport performs it only if that caller turn is still open (no end edge since), so a start that is delayed past its own end cannot cut a reply that began after the caller stopped. A performed cut sends Telnyx `clear` and closes the anonymous turn gate; the transport reopens that gate synchronously on the local speech-end edge, so a reply after the end edge is not gated by the cut itself; a stale tail is covered by the drain in Limitations, "Live stale audio". GPT-Live audio carries no item ID, so all agent audio without an ID is suppressed between the cut and the caller's speech end. Identified items stay gated per item. Signed-stream test `TestSignedStreamBargeInSuppressesStreamingLiveAudio` asserts no `media` after `clear` while the fake keeps streaming, and that audio resumes only after the detector's end edge; it fails with the gate disabled. The provider transcript is never a reopen trigger. Whether GPT-Live stops output promptly on a local cut is live-unverified. Live cut-reply audio carries no item ID, so a stale-audio drain applies after a cut. The drain and its live-unverified assumptions are described in Limitations, "Live stale audio"; see also Release blockers item 3. |
| R16 | Whether GPT-Live transcription carries any extra charge | O-LIVE pricing (silent) | Unverified. CallHarbor does not claim that GPT-Live transcription carries no extra cost. Automated tests do not check billing; an operator may check it as optional external validation. |
| R17 | Arbitrary model aliases or gateways (e.g. `gpt-live-1-codex`) | PRODUCT_SCOPE | Live: supported only if `session.started` echoes the same model and the requested audio format, otherwise fail closed (`model alias rewritten`, `audio format missing` tests). Realtime: the model is URL-selected and not checked, since the server may resolve an alias to a snapshot. The handshake proves only what it echoes. It does not prove that the model produces audio or calls the report tool. |
| R18 | Real-endpoint acceptance of out-of-band `response.create` for caller transcription (`conversation:"none"`, text-only, `item_reference`), and the extra quota it consumes (#113) | O-RT `response.create` reference, §4.1 | **UNVERIFIED.** Implemented and tested only against CallHarbor's independent emulators (`internal/realtime/realtimews/oob_test.go`, `internal/voicecall/duplex_test.go`, `internal/app/call_transcript_test.go`). The endpoint claim is unverified. An operator may check it as optional external validation; that check may incur provider charges. Failure is explicit: rejected, ignored, timed out, or unattributable requests flag the caller turn and make the transcript `two_party_incomplete`. Attribution heuristic: an `error` with no `error.event_id` is attributed only to the sole pending request with no response id and `error.param` empty or starting with `response`. Any other such error is an ordinary call error. Whether the real endpoint sends errors that match this heuristic is unverified. Residual leak: a gateway that strips both the metadata echo and the `conversation_id` field makes an out-of-band response indistinguishable from an ordinary one; its audio and agent text would then reach the call. This is not detected. Limitations: the timeout runs only when a server message is read, so a silent socket stays pending until the next message or close; caller text is model-derived and approximate, with local receive timing. Whether errors for a CallHarbor `response.cancel` echo `error.event_id` is unverified. If one does not, and no other out-of-band request is pending, it is handled as an ordinary call error. Closing #113 does not resolve R18, which remains an open unverified risk. Since #64, out-of-band requests carry `tools:[]` and `tool_choice:"none"`, so the session's `report_task_outcome` tool is not offered on them. Whether the endpoint accepts those two fields on an out-of-band `response.create` is unverified. |
| R19 | Real-endpoint acceptance of the `report_task_outcome` function tool on `realtime_ws`: that `session.update` accepts `tools` and `tool_choice:"auto"`, that the model calls the tool reliably before ending the call, and that a `conversation.item.create` of type `function_call_output` is accepted without a `response.create` (#64) | O-RT function calling and `session.update` reference | **UNVERIFIED.** Implemented and tested against CallHarbor's independent emulator (`internal/realtime/realtimews/task_report_test.go`, `internal/voice/task_ack_test.go`) and through the real app wiring with fake Telnyx and fake AI endpoints (`internal/app/call_outcome_test.go`). Not run against the real endpoint. The declared schema is minimal (`type`, `properties`, `required`, `enum`, `items` only); bounds and closed-object rules are enforced by `ParseReport`. **If the real endpoint rejects `tools` in `session.update`, call setup fails for `realtime_ws`**: the tool is not optional on that path, so this is a setup risk, not only a missing-assessment risk. This is a disclosed setup risk, not a release gate. It applies equally to any gateway or proxy in front of the endpoint. Other unverified points: `response.function_call_arguments.done` is also emitted for interrupted or cancelled responses (O-RT server reference, about line 7533). CallHarbor therefore does not treat the arguments as evidence on their own. A report is stored as `assessment.reported` only when its own `response.done` completes with status `completed`, and a cancelled, incomplete, failed or never-completed response leaves no assessment (#211). The #109 voicemail end uses the same rule (see R21). Emulator-verified only; whether the real endpoint sends `response.done` for the report's response id in this order is UNVERIFIED. After a tool-only response the model may stay silent until the next callee turn, which can meet the 30 s silence timeout. The assessment is not claimed for the real endpoint. That is unverified, and an operator may check it as optional external validation. Early media (N10): live-unverified whether carrier early media streams produce a final callee turn before answer. Storage does not count such a turn as answered when the effective reason is `no_answer` or `busy` and no answered event exists; whether real carrier early media can produce such a turn is unverified. |
| R20 | Task outcome on `live_ws`: whether the GPT-Live protocol offers a way for the model to report the outcome to CallHarborMCP. The pinned `session.delegation.created` event (`internal/realtime/livews/testdata/upstream/session.delegation.created.json`) carries only an event id, an offset and a delegation id and target. It carries no task text or arguments, so there is no report to read. A backend delegation path for normal conversation is prohibited (`.agents/PRODUCT_SCOPE.md` ~63, ~74). | O-LIVE `session.delegation.created` (pinned fixture); PRODUCT_SCOPE | **PROTOCOL LIMITATION (proposed for acceptance on #64; owner confirmation pending).** GPT-Live gives the model no client-owned channel to report a result without a backend delegation, which `.agents/PRODUCT_SCOPE.md` ~63/~74 prohibit. A `live_ws` call's task outcome is `unknown` with `assessment_unsupported`, or `failed` with call-event evidence when it was never answered. It is never success or failure taken from the model's words. Model self-assessment on `live_ws` is not claimed. Revisit only if GPT-Live adds a client-owned report event; any delegation-based path needs an owner-approved scope change in its own issue. |
| R21 | Voicemail recognition by the configured voice model, and the end it triggers (#109). The voice model decides voicemail from the audio it hears, with no Telnyx AMD and no extra service. The shared prompt (`service.VoicemailNotice`) tells it to decide only from what it hears, and a greeting or silence alone is not voicemail. The notice adds about 439 bytes to every rendered instruction and counts toward the brief byte limit (`TestRenderVoicemailNoticeCountsTowardMaxBytes`). It is kept on both protocols: on `live_ws` it still lets the model follow the brief's leave-message instruction. The model reports through `report_task_outcome` with reason `voicemail`. The engine ends the call after that report's `response.done` completes with status `completed`, after any requested message has played, after 2 s of quiet, or after the 20 s drain cap, whichever comes first. The drain cap can cut a longer message. A caller speech onset that does not overlap agent audio cancels a pending end. Speech that starts while agent audio is audible does not cancel, because it may be the agent's own message echoing back, so that residual is recorded here. Mailbox tone risk: with no message, the answering machine's beep after the model's completed report is a caller speech onset over agent silence, so it cancels the pending end. Unless the model reports again, the call falls back to `caller_silence`. The model's own replies do not cancel. | #109 design; `docs/protocol/FEASIBILITY.md` R19; `internal/voice/voicemail.go` | **UNVERIFIED (live model).** Recognition quality is the model's, not CallHarbor's, and is not measured. Tests (`internal/voice/voicemail_test.go`, `internal/voicecall/duplex_voicemail_test.go`, `internal/app/call_voicemail_test.go`) use scripted decisions, labelled simulated, so they prove only the engine's response to a report, not recognition. A false positive ends a live call early, bounded by the reason requiring a usable report and a completed response. A person who answers after a confirmed report is hung up on unless the model corrects its report or the caller speaks without overlapping agent audio. Real-endpoint behaviour is unverified and may be checked as optional external validation. Release blocker 4 is closed by #165 (owner-approved). |
| R22 | Telnyx media start-up window (#232): whether real Telnyx keeps the media WebSocket responsive, and keeps the stream open, while the AI session starts, and how many caller frames it sends before the AI is ready | Telnyx media stream and WebSocket behaviour (no official timing for pre-start media); CallHarbor design | **UNVERIFIED (live Telnyx).** CallHarbor reads the media stream while the AI session starts. Caller frames that arrive in that window are queued (the most recent `MaxPreReadyFrames`, about 200 ms) and replayed in order, and older ones are dropped and logged by count. Ping responsiveness during a 6 s held handshake is shown only against CallHarbor's emulator (`TestSlowAIHandshakeKeepsMediaResponsive` in `internal/app`, which runs the fake Telnyx and fake AI for both protocols). Whether real Telnyx tolerates that window, how it treats a media socket that answers pings slowly, and how much audio it sends before setup completes are not measured. A real Telnyx media timeout or a long setup could still end the stream; that would show as `streaming.failed` or a stream drop and follow the stream-loss path in `docs/operations/calls-reference.md#stream-loss`. |
| R23 | Live voice with a ChatGPT sign-in (issue #234): whether a `live_ws` profile whose bearer is the owner's Sign in with ChatGPT access token can open a GPT-Live session, stream audio, and place a call on a ChatGPT plan | Sign in with ChatGPT preview limits, openai/codex#53003 (see below) | **UNVERIFIED, and likely blocked upstream.** The code sends the owner's token to `wss://api.openai.com/v1/live/sessions`, the same primary WebSocket and frameless path the `live_ws` adapter uses for API-key profiles. It makes no other claim: no tests run against the real endpoint, and no hosted request was made. The preview limits say audio input is not supported by the plan-usage flow. An upstream report (openai/codex#53003) says a freshly issued sign-in token gets HTTP 401 `no_matching_rule` on Live, while a managed Codex login does not. CallHarbor does not fall back to an API key or another model, so a rejected token shows as `auth_rejected` or `provider_rejected`, not as a working call. Plan entitlement and plan usage for voice are unverified until an owner test on a real installation (see `docs/operations/chatgpt-manual-verification.md`). Two routes are deliberately not used: the Codex-specific `/v1/live` path with `openai-alpha: quicksilver=v2`, and the Codex OAuth client id with `chatgpt.com/backend-api` or `~/.codex/auth.json`. Both depend on undocumented Codex internals and would not be the documented sign-in. No WebRTC or sideband transport is used, because the documented WebSocket protocol does not need one. |

### 6.1 Live voice with ChatGPT sign-in (R23) sources

- Preview limits, which apply to ChatGPT plan usage through Sign in with ChatGPT and `https://api.openai.com/v1`: audio and video input, the Files upload API and the transcription API are not supported by this flow. Source: `https://developers.openai.com/siwc/token-sharing-open-source/preview-limitations`.
- Upstream report, openai/codex#53003 (reproduced 2026-10-11 by a third-party app): a freshly issued Sign in with ChatGPT token completes a Responses text turn, but the Live session returns `401 no_matching_rule` on both Windows and WSL, while an existing managed Codex login connects over WebRTC. Source: `https://github.com/openai/codex/issues/53003`. The report is one third-party reproduction. It is not an OpenAI statement, and it is not verified here.
- Documented sign-in and token flow used by CallHarbor: `https://developers.openai.com/siwc/token-sharing-open-source/sign-in`. Its registration is `client_id=dynamic_agent_client` with a stable `ext_agent_host_id`, then the issued client id for later sign-ins.
- Self-hosted hosts: `https://developers.openai.com/siwc/token-sharing-open-source/self-hosted-vms`. Its sign-in happens on a computer with a browser, and the credentials are then moved to the VM. CallHarbor's paste-back sign-in completes on the server, so the host-specific attribution and revocation that page describes are not yet available to CallHarbor.
- Routes deliberately not used:
  - The Codex-specific `/v1/live` path with `openai-alpha: quicksilver=v2`, and the `chatgpt.com/backend-api` host. Both are undocumented Codex internals.
  - The Codex OAuth client id, and `~/.codex/auth.json`. CallHarbor uses only its own issued client id from the documented flow.
- Public Realtime, `gpt-realtime` with a client secret, is a separate path. It is not part of this feature, and the reports above do not establish that it works with the sign-in token.

## 7. Simulation limits

Emulator-only performance evidence (CPU, memory, disk, stage latencies and conversion costs for both modes) is in [development/performance.md](../development/performance.md). Its numbers are loopback emulator measurements, not provider or network figures.

### Barge-in measurements (emulator only)

These numbers come from loopback emulators (`telnyxfake`, the independent fake Realtime and Live servers), not from Telnyx or a live provider. They measure CallHarbor's own path: media frame in, provider event, Telnyx `clear` out. Real Telnyx `clear` latency is **unmeasured**.

Command: `mise exec -- go test -race -count=1 -run 'TestDuplexRealtimeBargeInProductionPath|TestDuplexLivePathBargeIn' -v ./internal/voicecall/`, repeated 5 times. All 5 runs passed under `-race`. All figures are from `-race` builds. The race detector slows execution, so these are not representative of a non-race build. Latencies without `-race` were not measured.

| Protocol | Metric (`BARGEIN_LATENCY` label) | n | min (ms) | max (ms) |
|---|---|---|---|---|
| `realtime_ws` | `frame->clear`: caller onset frame sent to Telnyx `clear` | 5 | 0.86 | 3.03 |
| `realtime_ws` | `provider-speech_started->clear`: provider `input_audio_buffer.speech_started` received to `clear` | 5 | 0.21 | 1.19 |
| `live_ws` | `first-barge-in-frame->clear`: first barge-in frame sent to Telnyx `clear` | 5 | 0.59 | 1.36 |

Live has no speech-start event, so its metric starts at the first barge-in frame (the onset the local detector acts on), not at a provider event. The earlier `provider-received-onset->clear` figure was removed: the fake provider's receive stamp is not ordered against the client's clear read, so its difference can be negative and is not a latency bound. Both bounds in the test (frame to clear under 500 ms) hold with wide margin on loopback.

#### Production-container barge-in evidence (#106)

This is autonomous emulator qualification. It is not a live test, and it does not establish Telnyx or provider behaviour. The Docker Compose E2E stack runs the production image with SQLite and, on one Docker network, independent emulators: the E2E simulator for Telnyx Call Control and signed webhooks, `telnyxfake` for the signed media WebSocket and the Telnyx playout model, and the fake Realtime and Live servers. Command: `mise exec -- bash scripts/e2e-compose.sh`. All emulators run on one host over loopback. Their latencies are not representative of Telnyx or any provider, and real interruption-to-silence latency is **unmeasured**.

`TestJourney` runs once per protocol (`realtime_ws` and `live_ws`). On the barge-in path it asserts the following (`e2e/journey_media.go`, `e2e/journey_test.go`):

| Check | What is asserted |
|---|---|
| Independent playout | Each outbound frame is fed once, at its arrival stamp, to a `telnyxfake.Playout`, in arrival order. Frames that arrive while the test is waiting are fed when drained, not when read. The emulator plays at real-time rate and returns its mark echoes to the app as inbound `mark` frames. |
| No cut audio after clear | For 500 ms after clear the test reads the media stream. It fails if any cut chunk reappears: the queued tail (payloads 10–29) or the late cut-item deltas sent after clear (payloads 30–32). |
| Realtime truncate | The truncate names `asst_1`, content index 0, and exactly one truncate is sent. `audio_end_ms` is non-negative, no more than the audio sent before clear, and within 40 ms of the emulator's played-at-clear value, in either direction. |
| Live control | Exactly one `session.thinking.append` follows the cut, checked at the cut and again at the end of the call. No `conversation.item.truncate` and no `response.cancel` is sent. |
| Continuation | After a caller quiet gap longer than `VADHangover`, and more than `StaleReplyGap` after clear, a new 10-chunk reply must reach the Telnyx stream byte-exact after the cut. Cut audio must not reappear anywhere after clear, through the end of the continuation. |
| Cut turn fidelity | The cut assistant turn is `interrupted_text_includes_unplayed`. Its `played_ms` is within 40 ms of the emulator's played-at-clear value in either direction, at most the bytes sent before clear plus 40 ms, and below `generated_ms`. |
| Latency | `E2E_BARGEIN_LATENCY` is logged with its onset (`onset=provider_speech_started` for realtime, `onset=caller_frame` for live). The test fails only above a 2000 ms sanity bound. |

Played-audio tolerance: 40 ms (two 20 ms chunks), used in both directions. The emulator counts whole bytes at 8 kHz. The product's estimate is per-chunk elapsed time, so at the cut it can differ by up to one chunk at the edge. Two chunks absorbs that edge and rounding. A larger gap means the two sides disagree about what the caller heard, and the test fails.

Measured values, from the final passing runs of the command above (labels as logged):

| Protocol | Metric | Result (2 final runs) | Onset (what the interval starts at) |
|---|---|---|---|
| `realtime_ws` | `E2E_BARGEIN_LATENCY` | 4–5 ms | `onset=provider_speech_started`: the harness pushes the provider's `input_audio_buffer.speech_started`. This is not a caller-frame measure. |
| `live_ws` | `E2E_BARGEIN_LATENCY` | 40–41 ms | `onset=caller_frame`: the first loud caller frame sent. Includes local VAD onset frames. |

The two onsets differ, so the two latencies are not the same measure and should not be compared as one.

Played accounting, final runs (values from `E2E_TRUNCATE` and `E2E_PLAYED`):

| Protocol | Run | Product played (`realtime_ws` only: truncate `audio_end_ms` = transcript `played_ms`; `live_ws` sends no truncate) | Emulator played at clear | Difference | Bytes sent before clear | Generated |
|---|---|---|---|---|---|---|
| `realtime_ws` | 1 | 361 | 358 | +3 ms | 600 ms | 600 ms |
| `realtime_ws` | 2 | 384 | 381 | +3 ms | 600 ms | 600 ms |
| `live_ws` | 1 | 395 | 392 | +3 ms | 600 ms | 600 ms |
| `live_ws` | 2 | 396 | 393 | +3 ms | 600 ms | 600 ms |

The product and the independent emulator agree within 3 ms in each of the four rows (two runs per protocol). The tolerance is 40 ms, two-sided.

An earlier version of this section reported a 130 ms gap (product 353 ms, emulator 224 ms). That gap was a harness defect, not a product overstatement. Frames the reader had already received were fed to the emulator late, at the emulator's current clock, so they started playing about 300 ms after they arrived. Their playout was pushed back, and the emulator dropped them at clear. The fix feeds each frame once, at its arrival stamp, and drains arrived frames before the clock moves. The product's accounting was not changed.

Continuation: in the final run the continuation reply was pushed about 1.5 s after clear, after a caller quiet gap of about 811 ms.

Mutation check (temporary, reverted): removing the cut gate in `AgentAudio` in `internal/telephony/telnyx/mediaserver.go` makes `TestDuplexProviderDropMidBargeIn` fail on both protocols (saved output: `/tmp/opencode/mut-drop-gate.log`: realtime 3 frames after clear, live 2 frames after clear), and `TestJourney` fail on both protocols through `assertNoCutAudioAfterClear`.

Coverage map. Existing tests cover the other barge-in risks. They are listed here so the evidence is not read as covering them.

| Area | Where it is disclosed | Tests |
|---|---|---|
| Cut, clear and gate, both protocols | §3 Interruption | `TestDuplexRealtimeBargeInProductionPath`, `TestDuplexLivePathBargeIn`, `TestSignedStreamBargeInSuppressesStreamingLiveAudio` (`telnyxfake`) |
| Provider socket dropped just after the cut | — (fault case, §7 evidence) | `TestDuplexProviderDropMidBargeIn` (both protocols; run ends `realtime.ErrDisconnected`, no agent media after clear) |
| Caller stops mid barge-in (cleanup) | — | `TestDuplexRealtimeStopMidBargeIn`, `TestDuplexLiveStopMidBargeIn` |
| Live overlap: a reply that starts while the caller is mid-utterance is not cut | Limitations, "Live overlap" | `TestLiveLocalOnsetOnlyCutsWhileAgentIsAudible` pins the audible-onset rule (a cut only on an onset while agent audio plays). No test pins the mid-utterance reply case, so that behaviour is disclosed, not tested. |
| Live stale cut reply (#108) | Limitations, "Live stale audio" | `TestDuplexLiveStaleCutReplyAfterEndIsDropped`, `TestShortCallerTurnsDoNotExtendStaleDrain`, `TestContinuousAnonStreamReleasedAtDrainBound`, `TestForcedTurnEndStartsStaleDrain`, `TestStaleTailAfterQuietGapPlaysPinned` (pinned residual) |
| Early reply before the end edge | Limitations, "Early reply before the end edge" (fixed for quiet-gap replies; within-gap residual pinned) | `TestDuplexLiveEarlyReplyHeldAndAttributedToNewUtterance`, `TestEarlyReplyAfterQuietGapIsHeldAndReleasedInOrder`, `TestHeldReplyDiscardCases`, `TestCutDiscardsHeldAudio`, `TestReplyWithinStaleReplyGapOfCutIsDropped` (pins the residual) |

### VAD measurements (fixtures only)

These numbers come from the detector run on recorded LibriSpeech speech, generated noise and hum, and a simulated echo path. They are **not** from a live line, a real speaker or a real Telnyx leg. The scenario, barge-in and echo-only tables are copied from one run of the committed tests at the committed constants: `VADThreshold` 520, `VADHangover` 400 ms, `NoiseMargin` 3.0. The detector has no echo gate. The probe tables are copied from `scripts/vad-sweep.sh` runs, and each run changes one constant.

Command: `mise exec -- go test -count=1 -run TestVAD -v ./internal/voicebridge/`. It runs the nine `TestVADEvidence*` tests. The harness lives in `internal/voicebridge` because the echo scenarios drive agent audio through the bridge. Each scenario logs one `VAD_EVIDENCE` line. The tests assert only the bounds listed under "Assertions" below. The three noise-floor unit tests are in `internal/audio/vad_test.go`.

Fixture set: 5 caller speakers (IDs 8297, 2086, 2035, 84 and 1988, one utterance each), 1 different-speaker agent clip (2277), 8 s white and pink noise (seeded), and 8 s 60 Hz hum. Total 398,560 bytes. Provenance, licence, levels and regeneration are in `internal/audio/testdata/vad/README.md`. Speaker sex is unverified, so speakers are described only by their estimated median F0.

Labels come from each clean clip's own energy envelope, never from the detector. In the scenario tables, onset is measured from the labelled start and end latency from the labelled end. The per-caller barge-in tables measure from `firstAudible`, the first caller frame at or above `VADThreshold`, which is the earliest frame the detector can call speech. `splits` counts extra Start or End edges inside one labelled utterance. `false_onsets` counts Start edges outside every labelled region. An end latency of `-` means no end edge was recorded. A `0` is a real 0 ms value.

Speech levels are set by the 90th-percentile 20 ms frame RMS. Noise is set by whole-signal RMS, and SNR is relative to the speech level. Echo is the agent clip at the agent level, scaled by the echo return loss (ERL), delayed 300 ms (agent start 200 ms plus 100 ms of echo path), and μ-law round-tripped.

#### Scenario results (committed constants)

| Scenario (`scenario=`) | Utt. | Detected | Missed | False onsets | Splits | Onset p50 / max (ms) | End p50 / max (ms) |
|---|---|---|---|---|---|---|---|
| `clean_speech_-24dBFS` | 5 | 5 | 0 | 0 | 4 | 40 / 360 | 240 / 360 |
| `clean_speech_-30dBFS` | 5 | 5 | 0 | 0 | 8 | 60 / 700 | 240 / 300 |
| `clean_speech_-36dBFS` | 5 | 5 | 0 | 0 | 20 | 120 / 1500 | 0 / 0 |
| `speech_over_noise-white-seed110_snr_20dB` | 5 | 5 | 0 | 0 | 8 | 60 / 700 | 240 / 300 |
| `speech_over_noise-white-seed110_snr_10dB` | 5 | 5 | 0 | 0 | 18 | 100 / 3240 | 0 / 0 |
| `speech_over_noise-white-seed110_snr_0dB` | 5 | 0 | 5 | 5 | 0 | - / - | - / - |
| `speech_over_noise-pink-seed111_snr_20dB` | 5 | 5 | 0 | 0 | 8 | 40 / 700 | 240 / 300 |
| `speech_over_noise-pink-seed111_snr_10dB` | 5 | 5 | 0 | 0 | 9 | 60 / 1480 | 260 / 300 |
| `speech_over_noise-pink-seed111_snr_0dB` | 5 | 0 | 5 | 5 | 0 | - / - | - / - |
| `noise_only_noise-white-seed110_-30dBFS` | 0 | 0 | 0 | 1 | 0 | - / - | - / - |
| `noise_only_noise-white-seed110_-40dBFS` | 0 | 0 | 0 | 0 | 0 | - / - | - / - |
| `noise_only_noise-white-seed110_-50dBFS` | 0 | 0 | 0 | 0 | 0 | - / - | - / - |
| `noise_only_noise-pink-seed111_-30dBFS` | 0 | 0 | 0 | 1 | 0 | - / - | - / - |
| `noise_only_noise-pink-seed111_-40dBFS` | 0 | 0 | 0 | 0 | 0 | - / - | - / - |
| `noise_only_noise-pink-seed111_-50dBFS` | 0 | 0 | 0 | 0 | 0 | - / - | - / - |
| `noise_only_hum-60hz_-30dBFS` | 0 | 0 | 0 | 1 | 0 | - / - | - / - |
| `noise_only_hum-60hz_-40dBFS` | 0 | 0 | 0 | 0 | 0 | - / - | - / - |
| `noise_only_hum-60hz_-50dBFS` | 0 | 0 | 0 | 0 | 0 | - / - | - / - |
| `clicks_5ms_every_300ms` | 0 | 0 | 0 | 0 | 0 | - / - | - / - |
| `clicks_10ms_every_300ms` | 0 | 0 | 0 | 0 | 0 | - / - | - / - |
| `barge_no_echo_agent_-24dBFS` | 5 | 5 | 0 | 0 | 8 | 60 / 700 | 240 / 300 |
| `barge_no_echo_agent_-18dBFS` | 5 | 5 | 0 | 0 | 8 | 60 / 700 | 240 / 300 |
| `barge_no_echo_agent_-12dBFS` | 5 | 5 | 0 | 0 | 8 | 60 / 700 | 240 / 300 |
| `barge_over_echo_erl_6dB` | 5 | 2 | 3 | 5 | 0 | 3480 / 3480 | 300 / 300 |
| `barge_over_echo_erl_9dB` | 5 | 2 | 3 | 5 | 2 | 2460 / 2460 | 300 / 300 |
| `barge_over_echo_erl_12dB` | 5 | 3 | 2 | 5 | 2 | 2460 / 2540 | 240 / 300 |
| `barge_over_echo_erl_15dB` | 5 | 5 | 0 | 0 | 8 | 40 / 380 | 240 / 300 |
| `barge_over_echo_erl_20dB` | 5 | 5 | 0 | 0 | 8 | 60 / 380 | 240 / 300 |
| `barge_over_echo_erl_30dB` | 5 | 5 | 0 | 0 | 8 | 60 / 700 | 240 / 300 |

The barge-in and over-echo rows in this table take onset from the labelled start, so they are not the same reference as the per-caller tables below.

#### Barge-in with no echo

Onset in ms from `firstAudible`, with agent playout and no echo. The clean column is the same caller with no agent audio.

| Speaker | Clean (ms) | Agent −24 dBFS (ms) | Agent −18 dBFS (ms) | Agent −12 dBFS (ms) |
|---|---|---|---|---|
| 8297 | 40 | 40 | 40 | 40 |
| 2086 | 40 | 40 | 40 | 40 |
| 2035 | 40 | 40 | 40 | 40 |
| 84 | 40 | 40 | 40 | 40 |
| 1988 | 360 | 360 | 360 | 360 |

The delta to the same caller's clean onset is 0 ms in every cell. Asserted: each delta is at most `evalNoEchoDelta` (100 ms). This is a regression guard, not a measurement. The caller leg is identical to the clean leg, and agent playout goes through the bridge, so the delta is 0 by construction. The test fails if the bridge starts gating caller speech on agent audio.

#### Barge-in over echo

Onset in ms from `firstAudible`. `miss` means no Start edge at all.

| Speaker | ERL 6 dB | ERL 9 dB | ERL 12 dB | ERL 15 dB | ERL 20 dB | ERL 30 dB |
|---|---|---|---|---|---|---|
| 8297 | 2440 | 2440 | 2440 | 40 | 40 | 40 |
| 2086 | 3460 | 2100 | 2100 | 20 | 40 | 40 |
| 2035 | miss | miss | miss | 40 | 40 | 40 |
| 84 | miss | miss | miss | 20 | 40 | 40 |
| 1988 | miss | miss | 2200 | 40 | 40 | 360 |

Asserted: at ERL 15 dB and above, every caller is detected within 500 ms of `firstAudible`. ERL 6, 9 and 12 dB are logged, not asserted.

#### Echo only (no caller speech): false onsets

False Start edges from agent audio alone, by agent level and ERL. `—` means that level and ERL were not measured.

| Agent level | ERL 6 | ERL 9 | ERL 12 | ERL 15 | ERL 20 | ERL 25 | ERL 30 |
|---|---|---|---|---|---|---|---|
| −30 dBFS | — | 0 | 0 | 0 | 0 | 0 | 0 |
| −24 dBFS | 2 | 1 | 1 | 0 | 0 | — | 0 |
| −18 dBFS | — | 1 | 2 | 1 | 0 | 0 | 0 |
| −12 dBFS | — | 1 | 1 | 1 | 1 | 2 | 0 |

Asserted: at −24 dBFS and ERL 15 dB or more, zero false onsets. Every other cell is a logged residual. The −12 dBFS row is the loudest agent level tested. In this run it gives one false onset at ERL 9 to 20 dB, two at ERL 25 dB and none at ERL 30 dB. The removed echo bound was measured against this row (see "Rejected echo bound" below).

#### Noise floor, steady line and pauses

- **Noise only, −30 dBFS:** 1 false onset each for white noise, pink noise and hum. **−40 and −50 dBFS:** 0 for all three. Asserted: no onset at −40 or −50 dBFS.
- **Clicks, 5 ms and 10 ms every 300 ms** (±20000): 0 false onsets. Asserted.
- **Steady 1000-RMS 60 Hz line for 1500 frames (30 s):** 1 Start, 0 End. The line is above `VADThreshold` and never quiet by the gate, so the floor never learns it. The detector starts once and does not end. Asserted: at most one Start.
- **The same line with `ResetCallerSpeech` every 750 frames** (the forced turn end in `mediaserver.go`): `resets=1 starts=2`. Asserted: one re-arm per reset, so starts = resets + 1.
- **Pauses inside labelled clean speech at −30 dBFS, 20 ms frames, n=40:** p50 3, p90 7, p99 24, max 24 frames. Logged.
- **Floor learning during playback:** the floor also learns from sub-gate audio while the agent plays, so sub-gate echo or noise on the caller leg moves it. Up is +1% of the difference per quiet frame and down is −20%. No delay was seen on these fixtures. It is unmeasured beyond them.

#### Probes (one constant changed per run)

These are the probes from `scripts/vad-sweep.sh`. Each row changes one constant from its committed value. The committed run is in the tables above.

**`VADThreshold`** (committed 520). Absolute RMS below which a frame is never speech.

| `VADThreshold` | Echo-only −24 dBFS false onsets, ERL 6/9/12/15 | Echo-only −18 dBFS false onsets, ERL 9/12/15 | Echo-only −12 dBFS false onsets, ERL 9/12/15/20/25/30 | Over-echo at ERL 6/9/12/15 dB: detected of 5 (false onsets) | Noise-only false onsets, white −30 / hum −40 dBFS | No-echo barge-in onset, callers 8297/2086/2035/84/1988 (ms) |
|---|---|---|---|---|---|---|
| 300 | 1/1/2/1 | 1/1/1 | 1/1/1/1/1/2 | 1 (5) / 2 (5) / 2 (5) / 2 (5) | 1 / 1 | 40/40/40/40/40 |
| 520 (kept) | 2/1/1/0 | 1/2/1 | 1/1/1/1/2/0 | 2 (5) / 2 (5) / 3 (5) / 5 (0) | 1 / 0 | 40/40/40/40/360 |
| 700 | 1/1/0/0 | 1/1/1 | 1/1/1/1/0/0 | 2 (5) / 3 (5) / 5 (0) / 5 (0) | 1 / 0 | 40/220/40/40/620 |

At 300, the white-noise speech row at 10 dB SNR detects 0 of 5 with 5 false onsets, so `SpeechOverNoise` fails. `NoiseOnly` fails (white and hum at −40 dBFS, 1 false onset each). `BargeInOverEcho` fails at ERL 15 dB (two callers at 2440 and 3260 ms, three not detected). `EchoOnlyNoFalseOnset` fails (1 false onset at −24 dBFS, ERL 15 dB). At 700, `CleanSpeech` fails (−36 dBFS: 3 of 5 detected, onset p50 1040 ms), and `BargeInOverEcho` fails (caller 1988 at 620 ms for ERL 20 and 30 dB, over the 500 ms bound). At 700 the −24 dBFS echo-only false onsets fall to 1/1/0/0 at ERL 6 to 15 dB, but clean −36 dBFS detection and the 1988 barge-in onset are worse. 520 is kept.

**`VADHangover`** (committed 400 ms). Silence needed before End.

| `VADHangover` | Clean −24/−30/−36 dBFS: splits | Pink 20 dB: splits | Barge-in −24 dBFS: splits | Clean −30 dBFS: End p50 / max (ms) | Echo-only −24 dBFS false onsets, ERL 6/9/12/15/20/30 | Echo-only −18 dBFS false onsets, ERL 9/12/15 | Echo-only −12 dBFS false onsets, ERL 9/12/15/20/25/30 | Over-echo at ERL 6/9/12 dB: detected (false onsets) |
|---|---|---|---|---|---|---|---|---|
| 400 (kept) | 4/8/20 | 8 | 8 | 240 / 300 | 2/1/1/0/0/0 | 1/2/1 | 1/1/1/1/2/0 | 2 (5) / 2 (5) / 3 (5) |
| 300 | 9/9/23 | 11 | 9 | 200 / 200 | 2/3/2/0/0/0 | 2/2/3 | 1/1/2/3/2/0 | 3 (5) / 4 (5) / 4 (8) |
| 250 | 9/12/25 | 14 | 12 | 160 / 160 | 2/3/2/0/0/0 | 2/2/3 | 1/1/2/3/2/0 | 3 (5) / 4 (5) / 4 (8) |

Both shorter hangovers add splits to every clean-speech row. They also add echo-only false onsets at −24 dBFS (ERL 9 dB: 1 to 3, ERL 12 dB: 1 to 2), at −18 dBFS (ERL 15 dB: 1 to 3), and at −12 dBFS (ERL 15 dB: 1 to 2, ERL 20 dB: 1 to 3). Over-echo false onsets at ERL 12 dB rise from 5 to 8. Neither shorter value adds false onsets to clean speech, to speech over noise at 10 or 20 dB SNR, or to noise-only rows. 400 ms is kept because it has the fewest splits and the fewest echo-only false onsets. Summed over the echo-only rows at −24, −18 and −12 dBFS (all ERL values, not −30 dBFS), it gives 14 false onsets, against 23 at 300 ms and 23 at 250 ms. The longest labelled pause is 24 frames (480 ms). That is longer than every hangover tested, so a pause of that length can end an utterance at any of the three values.

**`NoiseMargin`** (committed 3.0). The speech gate is the larger of `VADThreshold` and noise floor × `NoiseMargin`. At 3.0 the floor gate sits about 9.5 dB above the tracked noise. For these fixtures that is close to the speech p90 at 10 dB SNR, which is the level that sets each clip's speech level. NoiseMargin 0 is the plain energy gate, the same gate as on main. Each row is one `scripts/vad-sweep.sh` run that changes only `NoiseMargin`. "Splits" counts extra edges inside a detected utterance (see the scenario table).

| `NoiseMargin` | White 10 dB: detected, splits, onset max (ms) | Pink 10 dB: detected, false onsets, splits, onset max (ms) | Noise only, false onsets: pink −30 / pink −40 dBFS | Failing `TestVAD` tests |
|---|---|---|---|---|
| 0 (plain gate, as on main) | 5 of 5, 8, 380 | 5 of 5, 1, 2, 360 | 1 / 2 | `SpeechOverNoise`, `NoiseOnly` |
| 2.0 | 5 of 5, 8, 780 | 5 of 5, 1, 2, 360 | 1 / 2 | `SpeechOverNoise`, `NoiseOnly` |
| 2.5 | 5 of 5, 10, 1480 | 5 of 5, 1, 8, 360 | 1 / 1 | `SpeechOverNoise`, `NoiseOnly` |
| **3.0 (kept)** | 5 of 5, 18, 3240 | 5 of 5, 0, 9, 1480 | 1 / 0 | none |
| 4.0 | 2 of 5, 6, 260 (detected only) | 5 of 5, 0, 14, 3240 | 1 / 0 | `SpeechOverNoise` |

The echo-only, over-echo and no-echo rows are identical in all five runs.

Why 3.0 is kept. The echo bound was rejected because it delayed clean barge-in on a line with no echo. The delay grew with agent level: none at −24 dBFS, up to 260 ms at −18 dBFS, and up to 1160 ms at −12 dBFS (see "Rejected echo bound"). The floor gate's cost is different in kind. It appears only on noisy lines, at about 10 dB SNR. On clean lines, and at 20 dB SNR, it changes nothing. In the `nm_0` run, 3 of the 101 `VAD_EVIDENCE` lines differ from the committed run, and all 3 are noise rows: white 10 dB, pink 10 dB and pink −40 dBFS. The clean, barge-in and echo-only rows are identical. Those noisy rows are where the plain gate produces its false onsets: pink noise at 10 dB SNR gives 1 and at −40 dBFS gives 2 with `NoiseMargin` 0, and 0 with 3.0.

The cost in those rows is later onset and more fragmentation at 10 dB SNR. White-noise speech goes from 8 splits and a 380 ms maximum onset to 18 splits and 3240 ms. Pink-noise speech goes from 2 splits and 360 ms to 9 splits and 1480 ms. The scenario tests do not bound onset latency for these rows, unlike `BargeInOverEcho`, which asserts 500 ms. Against that same 500 ms bound, the logged maxima would fail 3.0 (3240 and 1480 ms) and pass `NoiseMargin` 0 (380 and 360 ms). This comparison is from the logged numbers, not from an assertion that was run. The per-caller onsets show where the latency comes from:

| Caller (10 dB SNR) | White, `NoiseMargin` 0: splits, onset (ms) | White, 3.0: splits, onset (ms) | Pink, `NoiseMargin` 0: false onsets, splits, onset (ms) | Pink, 3.0: false onsets, splits, onset (ms) |
|---|---|---|---|---|
| 8297 | 2, 60 | 2, 60 | 0, 2, 60 | 0, 2, 60 |
| 2086 | 4, 40 | 7, 240 | 0, 0, 40 | 0, 4, 40 |
| 2035 | 0, 40 | 1, 60 | 1, 0, 40 | 0, 1, 60 |
| 84 | 0, 40 | 5, 100 | 0, 0, 40 | 0, 0, 80 |
| 1988 | 2, 380 | 3, 3240 | 0, 0, 360 | 0, 2, 1480 |

The 3240 ms onset is caller 1988 alone. Its pink-noise onset is 360 ms at `NoiseMargin` 0 and 1480 ms at 3.0. Caller 1988 is not the quietest caller; its speech level is mid-range. With no noise and no echo, its onset is also the latest of the five: 360 ms, against 40 ms for the other four (see "Barge-in with no echo"). That figure is measured from `firstAudible`, a different reference from this table, so the two are not directly comparable. At 3.0 the other four callers' onsets stay within 40 to 240 ms. The white-noise maximum is therefore one caller on one noise, not a general delay. The table's onsets are measured from the labelled start, and the per-caller data is from one scratch run that is not committed.

The trade is accepted on fixtures only. The floor gate's cost is confined to noisy lines, while a false onset on silence can start a barge-in. That judgement has not been checked on a live line. 2.5 keeps a pink-noise false onset at both 10 dB SNR and −40 dBFS. 4.0 detects 2 of 5 white-noise utterances at 10 dB SNR. `SpeechOverNoise` fails for `NoiseMargin` 0, 2.0, 2.5 and 4.0. 3.0 is the only tested value with no failing `TestVAD` assertion. That says nothing about latency, which the noise scenarios do not bound. `NoiseOnly` fails for 0, 2.0 and 2.5.

VADOnset (60 ms), `noiseRise` (0.01) and `noiseFall` (0.2) are **unswept**. These fixtures do not test their values.

#### Reproducing the probes

`scripts/vad-sweep.sh <output-dir>` runs the eight probes above (`thr_300`, `thr_700`, `hang_300`, `hang_250`, `nm_0`, `nm_2.0`, `nm_2.5`, `nm_4.0`). For each, it copies the tracked files of the working tree into a `mktemp -d` directory under `TMPDIR`, changes one constant there, runs `go test -count=1 -run TestVAD -v ./internal/voicebridge/`, and writes the output to `<output-dir>/LABEL.txt`. The repository is not modified. The script exits 0 once all probes have run. It prints `LABEL exit=N` for each probe. A non-zero N means that probe's run failed, and a failed assertion gives 1. Read the exit line of each probe.

The sweep run behind these tables had these exit statuses: `thr_300` 1, `thr_700` 1, `hang_300` 0, `hang_250` 0, `nm_0` 1, `nm_2.0` 1, `nm_2.5` 1, `nm_4.0` 1. The failing tests were `thr_300`: `SpeechOverNoise`, `NoiseOnly`, `BargeInOverEcho`, `EchoOnlyNoFalseOnset`; `thr_700`: `CleanSpeech`, `BargeInOverEcho`; `nm_0`: `SpeechOverNoise`, `NoiseOnly`; `nm_2.0`: `SpeechOverNoise`, `NoiseOnly`; `nm_2.5`: `SpeechOverNoise`, `NoiseOnly`; `nm_4.0`: `SpeechOverNoise`.

#### Rejected echo bound (removed)

Earlier in #110 the speech gate also had an echo bound. The gate was raised to the agent's echo reference minus `EchoSuppression` (20 dB), and the bridge tracked agent playout for that reference over an `EchoTail` of 600 ms. That bound is removed in this PR. It was rejected for one reason: it delays genuine no-echo barge-in whenever the agent is loud enough for the raised gate to exceed `VADThreshold`.

Reproduced at `13e2b96`, the last commit with the bound. The committed `TestVAD` passes there (9 of 9). A temporary probe, not committed, measured the no-echo barge-in onset against the same caller's clean onset:

| Agent level | 8297 (clean 40 ms) | 2086 (clean 40 ms) | 2035 (clean 40 ms) | 84 (clean 40 ms) | 1988 (clean 360 ms) |
|---|---|---|---|---|---|
| −24 dBFS, bound on | 40 (Δ 0) | 40 (Δ 0) | 40 (Δ 0) | 40 (Δ 0) | 360 (Δ 0) |
| −18 dBFS, bound on | 40 (Δ 0) | 220 (Δ +180) | 60 (Δ +20) | 40 (Δ 0) | 620 (Δ +260) |
| −12 dBFS, bound on | 700 (Δ +660) | 240 (Δ +200) | 760 (Δ +720) | 1200 (Δ +1160) | 1140 (Δ +780) |

The largest delay is +1160 ms (caller 84, −12 dBFS). On the current tree the no-echo rows give Δ 0 ms at all three levels (see "Barge-in with no echo").

The bound's only measured benefit is at −12 dBFS. Echo-only false onsets at ERL 20, 25 and 30 dB were 0, 0 and 0 with the bound (the `13e2b96` `TestVAD` run), against 1, 2 and 0 without it (the same code with `EchoSuppression` set to 200 dB, from the earlier sweep run). The bound was not kept, because it delayed no-echo barge-in by up to 1.16 s at the same agent level that it helped, and the fixtures show no benefit at −24 or −18 dBFS.

#### Residuals (logged, not asserted)

- **Echo at 6 to 12 dB ERL, −24 dBFS:** 2, 1 and 1 false onsets. Over-echo barge-in is detected by 2 of 5 callers at ERL 6 dB, 2 of 5 at ERL 9 dB and 3 of 5 at ERL 12 dB.
- **Echo at −18 dBFS:** 1, 2 and 1 false onsets at ERL 9, 12 and 15 dB.
- **Echo at −12 dBFS:** one or two false onsets at ERL 9 to 25 dB (table above).
- **Quiet speech at −36 dBFS:** splits into 20 edges across the five utterances (about 4 per utterance). Onset can take up to 1500 ms.
- **0 dB SNR speech:** not detected (0 of 5 for white and pink noise). Each gives 5 false onsets.
- **10 dB SNR speech:** detected (5 of 5 for both noises) but fragmented, with 18 splits for white noise and 9 for pink. One white-noise onset is at 3240 ms. The extra fragmentation and the late onset come from the floor gate (`NoiseMargin` 3.0), which sits near the speech p90 at 10 dB SNR. With the plain energy gate (`NoiseMargin` 0), white noise still gives 8 splits (the same as clean speech) and a 380 ms maximum onset. The trade is in the NoiseMargin table above.
- **Stationary noise at −30 dBFS:** 1 false onset each for white, pink and hum. Their first frames are above `VADThreshold`, so the floor has not yet learned them.

#### Echo: residual statement

There is no echo gate and no acoustic echo cancellation (AEC). Agent echo that returns to the caller leg above the speech gate (`VADThreshold`, or the noise floor times `NoiseMargin`) reads as caller speech. On `live_ws`, which has no provider speech-start event, such a frame can self-interrupt the agent. The design relies on handset and network echo control to keep echo below the gate. The fixtures cover echo only through the simulated echo path in the echo-only and over-echo rows above. Echo on a real line is not measured.

#### Assertions

These are the assertions in `internal/voicebridge/vad_scenarios_test.go` and `vad_evidence_test.go`, in full. Everything else in this section is logged.

1. **`TestVADEvidenceCleanSpeech`:** at −24, −30 and −36 dBFS, every clean utterance is detected.
2. **`TestVADEvidenceSpeechOverNoise`:** at 20 and 10 dB SNR, over white and pink noise, every utterance is detected and there are zero false onsets. The 0 dB SNR rows are logged only.
3. **`TestVADEvidenceNoiseOnly`:** at −40 and −50 dBFS, white noise, pink noise and hum give zero Start edges. The −30 dBFS rows are logged only.
4. **`TestVADEvidenceClicks`:** 5 ms and 10 ms clicks give zero Start edges.
5. **`TestVADEvidenceBargeInNoEcho`:** at −24, −18 and −12 dBFS, every caller is detected, and barge-in onset is within `evalNoEchoDelta` (100 ms) of the same caller's clean onset.
6. **`TestVADEvidenceBargeInOverEcho`:** at ERL 15 dB and above, every caller is detected within 500 ms of `firstAudible`. ERL 6, 9 and 12 dB are logged only.
7. **`TestVADEvidenceEchoOnlyNoFalseOnset`:** at −24 dBFS and ERL 15 dB or more, zero Start edges. Every other row is logged only.
8. **`TestVADEvidenceSteadyLine`:** the 30 s steady line gives at most one Start. With `ResetCallerSpeech` every 750 frames, starts equal resets + 1, so the detector re-arms once per reset.
9. **`TestVADEvidencePauses`:** logged only.

Noise-floor unit tests in `internal/audio/vad_test.go`: `TestVADNoiseFloorLearnsAndRaisesGate` (a tone above `VADThreshold` is speech before the floor is learned and not speech after), `TestVADResetKeepsNoiseFloor` (`Reset` keeps the learned floor) and `TestVADHangoverDoesNotTrackFloor` (quiet frames inside an open utterance do not move the floor).

### Limitations

- **Echo is not gated, and echo above the speech gate can self-interrupt `live_ws`.** There is no echo gate and no acoustic echo cancellation. Agent echo that returns to the caller leg above the speech gate (`VADThreshold`, or the noise floor times `NoiseMargin`) reads as caller speech, and on `live_ws` (no provider speech-start) it can interrupt the agent. On the fixtures, echo at −24 dBFS gives 2, 1 and 1 false onsets at ERL 6, 9 and 12 dB. At −18 dBFS it gives 1, 2 and 1 at ERL 9, 12 and 15 dB, and at −12 dBFS 1 to 2 at ERL 9 to 25 dB (see "Echo only (no caller speech): false onsets" above). The design relies on handset and network echo control to keep echo below the gate. Standards: 3GPP TS 26.131 §5.7.4 specifies a handset TCLw of at least 46 dB at any volume setting and recommends 55 dB at nominal volume (V19.0.0 §6.7.4 and §7.7.4 repeat this). ITU-T G.168 §6.4.2 uses a minimum ERL of 6 dB in its tests and covers network echo cancellers, not acoustic echo. Neither standard measures this detector's echo path, and no threshold here is derived from either.
- **Live echo is unverified.** The echo path in the fixtures is simulated. Echo on a real line, and the handset and network echo control the design relies on, are not measured. An echo bound was tried and removed: it would have removed loud (−12 dBFS) echo onsets, but it delayed no-echo barge-in by up to 1.16 s at the same agent level (see "Rejected echo bound" above).
- **Energy VAD false onsets at low SNR.** The local detector (`internal/audio/vad.go`) is RMS-energy based with an adaptive noise floor. At 0 dB SNR, both white and pink noise hide the speech (0 of 5 detected), and noise produces onsets. At 10 dB SNR, speech is detected but fragmented, and one onset is late (3240 ms, white noise). The extra fragmentation and the late onset come from the noise-floor gate (`NoiseMargin` 3.0); the plain energy gate (`NoiseMargin` 0) still gives 8 splits on white noise at 10 dB. The NoiseMargin table gives the trade. Stationary −30 dBFS white noise, pink noise and hum each give 1 false onset, because they are above `VADThreshold` from their first frame. Real line noise, which is not stationary, is not measured. Thresholds are fixture-chosen and live-unverified.
- **Speech over steady line noise at −30 dBFS.** A stationary line at speech level reads as speech from its first frame, before the floor has learned it (see the noise-floor section above). A steady line above the gate is not absorbed; see Turn-length bound.
- **Clean quiet speech is fragmented.** At −36 dBFS, clean speech splits into about 4 extra edges per utterance, and onset can take 1.5 s. Quiet callers are a known residual.
- **Live stale audio (live-unverified).** GPT-Live audio carries no item ID. After a local cut the anonymous gate suppresses unidentified audio until caller speech ends. A stale-audio drain then drops unidentified audio while the cut reply's tail keeps arriving with gaps shorter than `telnyx.StaleReplyGap` (300 ms), for at most `telnyx.StaleDrainMax` (2 s) after the first reopen following the cut. A quiet gap of `StaleReplyGap` or more ends the drain, even while the gate is still closed. Residual limit: a cut reply that pauses for at least 300 ms and then resumes plays, before or after the end edge, because without an item ID it cannot be told from a new reply. This is pinned by `TestStaleTailAfterQuietGapPlaysPinned` and `TestQuietGapWhileGateClosedEndsDrainForNewReply` in `internal/telephony/telnyx/turn_test.go`. A genuine reply that begins within 300 ms of stale audio is treated as its continuation and dropped, see Early reply before the end edge. A reply after a quiet gap of 300 ms or more is held until the end edge. Emulator tests: `TestDuplexLiveStaleCutReplyAfterEndIsDropped` (continuous tail dropped, later reply plays byte-exact), `TestShortCallerTurnsDoNotExtendStaleDrain`, `TestContinuousAnonStreamReleasedAtDrainBound`, and `TestForcedTurnEndStartsStaleDrain`. The drain rests on two live-unverified assumptions: (a) the provider sends no audio deltas, such as silence padding, while it is not producing speech; (b) a cut reply's in-flight tail arrives without a gap of `StaleReplyGap` or more. Neither assumption is verified against a real provider. Optional external validation may test them; it is not a release gate.
- **Real Telnyx clear latency is unmeasured.** The figures above are emulator-only.
- **No answering-machine detection.** AMD is a separately billed Telnyx add-on and is prohibited, including opt-in. The transport has no voicemail detection: a greeting reaches the engine as caller speech. On `realtime_ws` only, the voice model may decide voicemail from what it hears and report it (see the next Limitation). On `live_ws` a voicemail greeting is still treated as caller speech, and CallHarbor sends no voicemail report or early hangup. The model is instructed to follow the brief's voicemail instruction (leave a message only if asked) and then stop speaking (live-unverified, R21). The existing 30 s bidirectional silence watchdog, measured from the later of the caller's last speech or the end of queued agent playout, then ends the call as `caller_silence`. That reason records silence, not a voicemail or a successful task, and the outcome stays `assessment_unsupported`. If the model keeps speaking, or the mailbox keeps playing prompts or tones, each burst restarts the window and the call can run until `max_duration`. Emulator-only evidence (simulated provider, not model behaviour): `TestDuplexLiveVoicemailThenSilenceEnds`.
- **Voicemail end is the model's report only (#109, simulated and emulator-verified; live-unverified).** On `realtime_ws`, the voice model may report voicemail through `report_task_outcome` with reason `voicemail`. CallHarbor ends the call only after a `completed` `response.done` for the same response, after any queued message has played, and after 2 s of agent-audio quiet, or after the 20 s drain cap since the confirmation, whichever comes first. The drain cap can cut a longer message that is still playing. The end reason is `voicemail_reported`, which records the model's claim, not a verified voicemail. A usable later report with another reason cancels a pending hangup, so a person who answers during the greeting can be corrected by the model. A caller speech onset that does not overlap agent audio also cancels a pending end. Mailbox tone risk: a no-message answering machine beeps after the model's completed report, and that beep is a caller speech onset over agent silence, so it cancels the pending end. Unless the model reports again, the call falls back to `caller_silence`, which is the documented safe outcome. Speech that starts while agent audio is audible does not cancel, because it may be the agent's own message echoing back; this is a residual. The model's own replies never cancel it. A false cancel falls back to `caller_silence` or `max_duration`, which is safe. Residual: a person who picks up after a confirmed voicemail report is hung up on unless the model corrects its report or the caller speaks without overlapping agent audio. The engine does not check the audio, and real-model recognition is unverified. Precedence: a `caller_silence` stop wins over a voicemail stop. `live_ws` has no voicemail end (`VoicemailEndCall` Unavailable); its greetings are never ended early, and its outcome stays `assessment_unsupported`. On `live_ws` a voicemail call ends later on `caller_silence` (see the no-answering-machine-detection Limitation above).
- **DTMF is not forwarded to the model and never logged.** Digits are dropped at the boundary.
- **Realtime local VAD feeds silence accounting and voicemail correction, not barge-in.** On `realtime_ws`, provider speech-start drives barge-in. The local detector feeds the silence watchdog, and each local speech-start edge that is not audible over agent audio also cancels a pending voicemail end (`pumpSpeech` calls `vm.callerSpeech`). A local edge cannot cut agent audio on this protocol.
- **Early reply before the end edge (fixed for quiet-gap replies; emulator-verified, live-unverified).** The caller's turn ends only after the local 400 ms hangover (`VADHangover`), so a provider reply can start before the caller's end edge while the anonymous gate is still closed. A reply that begins after a quiet gap of at least `telnyx.StaleReplyGap` (300 ms) since the cut or the last stale chunk is now held in a bounded buffer (`telnyx.MaxHeldAgentBytes`, 256 KiB) and released in order at the end edge, or at a forced turn end, before any later chunk. It reaches Telnyx up to about 400 ms later than it arrived. Held audio is booked to the new reply's utterance, not to the cut turn. Held audio is discarded, and the stale drain re-armed, in these cases:
  - caller speech resumes while the gate is closed (the held reply is not the answer to a finished turn);
  - the held total would exceed 256 KiB (overflow falls back to the drop behaviour);
  - a cut or the stream close.

  Residuals, all live-unverified:
  1. A reply that begins within `StaleReplyGap` of the cut or of stale audio cannot be told from the cut tail, so it is dropped, then drained for up to `StaleDrainMax`. Protocol cause: the primary `live_ws` WebSocket gives no item ID, no audio timing and no output-audio-done event. This is unchanged, and it is pinned by `TestReplyWithinStaleReplyGapOfCutIsDropped` in `internal/telephony/telnyx/turn_test.go`. Scope of the held window: holding also widens which post-gap chunks play. Any unidentified chunk that arrives after a quiet gap of `StaleReplyGap` before the end edge is now held and released, not dropped. Before this change those chunks were dropped while the gate was closed. A continuous stream that keeps a gap under `StaleReplyGap` is still dropped as the cut tail.
  2. Held audio is lost when caller speech resumes before the end edge (see the discard cases above).
  3. Up to about 400 ms of added latency for a held reply, the hangover.
  4. Overflow (256 KiB held) discards the held reply, which is the pre-fix behaviour.
  5. Transcript text is not re-attributed with the audio. Audio is booked to the new utterance on release, but the transcript recorder books agent text when each event arrives (`transcript.Recorder` maps each agent event through `SourceOf`, which reads the current utterance: `Recorder.Observe` and `agentTurnLocked` in `internal/transcript/recorder.go`). Effects, from code reading and not observed in a transcript run:
     - Agent text deltas that arrive before the caller's end edge are booked to the cut turn, not the new reply. The cut turn's text can then include words of the next reply while it is still labelled `agent_text_includes_unplayed` (`FlagAgentUnplayed`). That flag is set for an interrupted entry, in `revisionLocked` and `summaryFlagsLocked`.
     - If all of the new reply's text arrives before the edge, the new turn has audio and no text. Its entry is `FidelityUnavailable` with the `agent_transcript_missing` flag (`FlagAgentMissing`, set in `revisionLocked` and `summaryFlagsLocked`). It is not `agent_text_not_played`, because it did play.
     - The cut turn's end time is extended by audio booked to it (`touchLocal`; the entry end is read in `revisionLocked`). This is pre-existing: the recorder sees every provider audio event at arrival, before the sink gate (`voice.pumpDownlink` calls the event sink before `bridge.Play`), so dropped audio extended the cut turn before #106 as well.
     - Pre-existing or new: the booking path (`SourceOf` at arrival) predates #106. The same call sites exist at `c4f2932`, so the text booking is pre-existing. What #106 changes is that held audio now plays under the new utterance, so the mismatch between audio and text is new for early replies.
     - Text attribution: the provider-timeline split of Live agent text is implemented under #117 (see the Live attribution note above). It joins a late delta to the previous utterance only with caller-fragment evidence, and only one step back. It does not cover an early reply held before the end edge. Held audio reaches the recorder as `EventAudio` under the utterance current at arrival, while the sink books it to the new utterance at release. The text is therefore booked to the cut turn. Fixing this needs a bridge or sink change and is out of scope here. A residual also remains where the previous utterance has no text: its first adopted delta makes it timed, so later deltas before the next caller fragment join it too, still one step back, and the case is not verified live.

  Emulator tests: `TestDuplexLiveEarlyReplyHeldAndAttributedToNewUtterance` (production path), `TestEarlyReplyAfterQuietGapIsHeldAndReleasedInOrder`, `TestHeldReplyDiscardCases`, `TestCutDiscardsHeldAudio`, and `TestQuietGapWhileGateClosedEndsDrainForNewReply` in `internal/telephony/telnyx/turn_test.go`. This affects `live_ws` only. Realtime gates by item ID and is not affected.
- **Turn-length bound.** A caller turn the local detector never ends (stuck line noise, a media pause) is force-ended after `telnyx.MaxCallerTurn` (15 s). The gate then reopens and the detector is reset. A steady line above the gate can re-arm the detector on its next frame, which holds the call active again (see "Noise floor, steady line and pauses" above, where one reset gives 2 Starts; `TestVADEvidenceSteadyLine` asserts one re-arm per reset). The bound therefore frees the turn gate but does not end `caller_silence` for a persistent line above the gate. A genuine turn longer than 15 s is also force-ended early, so the agent may reply into it.
- **Live overlap.** A Live reply that starts while the caller is mid-utterance is not cut, because its start edge was stamped not audible. The engine cuts only on the onset of a caller turn while agent audio is already playing.

### Release blockers (#73)

Item 4 was a substantive product blocker and is closed by #165 (owner-approved limitation). Item 1 is resolved by emulator qualification in #106. Items 2, 3 and 5 are addressed on the emulator, with the residuals and live-unverified points stated in each item and in Limitations. None of these items requires a live call. These are recorded here so the release decision does not depend on the PR body.

1. **Autonomous emulator qualification of barge-in (#106): resolved, emulator-only.** Both protocols are exercised through the production container path against independent emulators (see §7, "Production-container barge-in evidence (#106)"). This establishes CallHarbor's own barge-in behaviour on the emulator stack. It does not establish real Telnyx or provider behaviour. Unmeasured: real `clear` latency, real interruption-to-silence latency, real barge-in behaviour on both protocols, and the Live cut-reply behaviour on a real provider. Real provider or telephony calls are optional external validation, not a release blocker. `Live Telnyx tested` stays **false** because no live call has been made.
2. **Live context gap.** Resolved in #107 (emulator-verified; live-unverified). Live has no truncate. Discarded reply text stays in the model's context, as the voice-server-controls guide documents, and a corrective instruction cannot retract audio the caller has already heard. The engine therefore sends one `session.thinking.append` (`delegation_id` null) after an audible cut of unidentified audio, saying that playback was stopped and the caller did not hear the rest. The note is sent under O-LIVE-CTL (retrieved 2026-12-11) and chosen over `session.instructions.append` because its documented schema describes silent context that does not directly request speech. Residuals: the unheard text is not removed from context; the note's effect on the model is live-unverified, and whether it survives context compaction is unverified; the note carries no cut position, so the model is not told which part was heard (Live audio-to-reply attribution is a local estimate), and it may repeat heard parts or assume unheard parts were heard; agent echo that self-interrupts `live_ws` also sends the note, whose "the caller interrupted you" wording is then wrong; a provider rejection of the event ends the call as a provider error; and the note is sent only for audible anonymous cuts, not for identified (Realtime) cuts or silent onsets.
3. **Live stale cut-reply audio.** Resolved in #108 (emulator-verified; live-unverified) with a disclosed protocol limitation: see Limitations, "Live stale audio". A cut reply that keeps streaming through the caller's turn and across the end edge is dropped. A cut reply whose stream pauses for at least `StaleReplyGap` and then resumes, before or after the end edge, cannot be told from a new reply without an item ID, and plays.
4. **Voicemail handling: CLOSED (#165, owner-approved limitation).** On `live_ws`, the model is instructed to follow the brief's voicemail instruction and then stop speaking (live-unverified, R21). The existing 30 s bidirectional silence watchdog then ends the call as `caller_silence`. This is an accepted limitation, not a voicemail report or early hangup, and it records no voicemail or success. If the model keeps speaking, or the mailbox keeps playing prompts or tones, each burst restarts the window and the call can run until `max_duration`. Emulator-only evidence (simulated provider): `TestDuplexLiveVoicemailThenSilenceEnds`. The rest is unchanged. #109 delivers the `realtime_ws` part. On `realtime_ws`, the voice model may report voicemail, and CallHarbor then ends the call after any requested message has played (reason `voicemail_reported`, which records the model's claim, not a verified voicemail). This is verified only by simulated decisions and emulators (see R21 and Limitations). `live_ws` has no voicemail end, because GPT-Live gives no client-owned report or end channel without a backend delegation path that `PRODUCT_SCOPE` prohibits (R20); the owner accepted the `caller_silence` path as the Live outcome in #165. Real-model recognition of voicemail is unverified (R21) and is optional external validation, not a release gate. Before #109, the agent could speak to an answering machine, and `PRODUCT_SCOPE` requires voicemail handling. Telnyx answering machine detection (AMD) is a paid per-call add-on: "Standard answering machine detection $0.002 per call; Premium $0.0065 per call" (https://telnyx.com/pricing/voice-api, checked 2026-11-26). AMD is prohibited even as opt-in. #109 must use the configured voice model's audio understanding; #114 removed the dial-request AMD option: the dial request no longer carries AMD or any other add-on key (`TestDialBodyKeysAreExactlyAllowlisted`, `TestMachineDetectionWebhookIsUnknownAfterTelephonyOnly`; app flow `TestCallFlowEndToEnd`).
5. **Early reply before the end edge and VAD/echo risks.** Early replies after a quiet gap are fixed in #106 (held until the end edge; emulator-verified, live-unverified). VAD/echo risks addressed in #110 (fixture-verified; live-unverified). The detector uses an energy gate with an adaptive noise floor and no echo gate. Agent echo above the speech gate reads as caller speech and can self-interrupt the agent on `live_ws`; the design relies on handset and network echo control. Residuals, recorded in Limitations: an early reply is held until the end edge only when it starts after a quiet gap of `StaleReplyGap`; one that starts within that gap of the cut is still dropped (see Limitations, "Early reply before the end edge"); the 400 ms hangover is unchanged; quiet callers (−36 dBFS) split into many edges and 0 dB SNR speech is not detected; and a steady line above the gate is not absorbed (see the 15 s bound). The residuals above remain disclosed limitations. #106 does not close them, and real-line validation is optional external work.

### #113: implemented in #120; open unverified risk R18

`realtime_ws` requests caller text by out-of-band response (§4.1). This is implemented and verified only against CallHarbor's independent emulators. Real-endpoint acceptance and the extra quota are **UNVERIFIED** and are recorded as open risk R18. Optional external validation may check them, and such a check may incur provider charges. Caller text is provisional until the out-of-band response's own `response.done` completes: `output_text.done` is not a final. On completion the one final is the response's text parts joined in order. A cancelled, incomplete or failed response, or one whose terminal event never arrives before the 30 s timeout, keeps its partial text and is flagged `two_party_incomplete`, never presented as complete. `live_ws` calls produce both parties natively, but a `live_ws` "complete" transcript also depends on open R16, whose extra-cost question is unverified and is not claimed as resolved.

All emulators (`telnyxfake`, the fake Realtime server and the fake Live server) are independent implementations of the **documented** behaviour. They cannot prove undocumented live behaviour (R2–R7, R15). Real first-audio latency, jitter, interruption-to-silence timing and live codec behaviour remain unmeasured on real providers. Optional external validation may measure them; it is not a prerequisite for the autonomous qualification in §7. `Live Telnyx tested` stays **false** unless an actual permitted live call is observed.
