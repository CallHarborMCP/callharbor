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
| T-API | https://github.com/team-telnyx/openapi `openapi/spec3.json` | commit `bf2eb8ed5b816213987fecae8fe33329e98cdd84`, sha256 `fc59cb60…eca18` | **No LICENSE file in the repo** (GitHub API `license: null`). We commit only a mechanical subset as an interface contract, with attribution. See risk R1. |
| T-MS | https://developers.telnyx.com/docs/voice/programmable-voice/media-streaming | retrieved 2026-11-23, no version on the page | docs |
| T-WH | https://developers.telnyx.com/docs/development/api-fundamentals/webhooks/receiving-webhooks | same | docs |
| T-GO | https://github.com/team-telnyx/telnyx-go `lib/webhook_verification.go` | `1eadc27ad02db074efeabe6640f622c830fdf36c` | MIT |
| T-NODE | https://github.com/team-telnyx/telnyx-node `src/lib/webhooks.ts` | `8c94bb302f0188dbdc66908df153ac52169363e1` | MIT |
| T-DEMO | https://github.com/team-telnyx/realtime-ai-demo | `a8c52b0faa30b97ef7c5fb2ea648f048f9b44a23` | **No license.** Facts only; no code was copied. |
| T-CLAW | https://github.com/team-telnyx/telnyx-openclaw-voice-call | `5c817de7a7a45222f5837cdb48396c3c7adf5341` | MIT |
| O-RT | https://developers.openai.com/api/reference/resources/realtime/client-events, …/server-events, https://developers.openai.com/api/docs/guides/realtime-conversations, …/realtime-costs | retrieved 2026-11-23 | docs |
| O-LIVE | https://developers.openai.com/api/reference/resources/live/primary-websocket, https://developers.openai.com/api/docs/guides/voice-websockets, …/live-conversations, …/live-delegation, …/live-migration, …/pricing | retrieved 2026-11-23 | docs |
| O-PY | https://github.com/openai/openai-python `src/openai/types/realtime/*`, `src/openai/types/live/*` | `f63f14b34754fa77fc839ac2cf95da3ef42e1f6a` | Apache-2.0 |

## Executable artifacts

| Artifact | What it proves |
|---|---|
| `api/upstream/telnyx/callcontrol.openapi.json` | Mechanical `$ref`-closed subset of T-API: `POST /calls`, `GET /calls/{id}`, hangup, `streaming_start`/`streaming_stop` and 7 webhooks. Regenerate with `scripts/update-telnyx-contract.sh`; `--check` fails on drift. |
| `internal/telephony/telnyx/contract_test.go` | CallHarbor's dial body validates against the official `CallRequest` JSON Schema for PCMU, PCMA and L16/16k. The official schema rejects 7 corrupted variants. The official webhook examples validate against their official schemas and parse. Malformed webhooks are rejected. |
| `internal/telephony/telnyx/signature_test.go` | Ed25519 over `timestamp|rawBody`, as stated in the T-API header description and implemented in T-GO and T-NODE. Covers a deterministic RFC 8032 key vector, raw-body tamper, reordered JSON, timestamp swap, ±300 s skew, ms/signed timestamps, base64url, short signature, the replay cache, and the media handshake signed over the exact `stream_url` including the query. |
| `internal/telephony/telnyx/media_test.go` | Documented `connected/start/media/stop/mark/dtmf/error` frames, string or number numerics, 18 negative frames, and the exact outbound `media/mark/clear` shapes. It also verifies **played audio after an interruption** against an independent playout emulator (`telnyxfake`). |
| `internal/audio/audio_test.go` | G.711 against ITU reference points and a 256-code round trip, L16 endianness, a 60 s chunked resampler with zero drift (8↔16↔24 kHz), RTP 32-bit wrap/loss/reorder, and stereo two-party alignment with gap fill and horizon bound. |
| `internal/realtime/realtimews/*_test.go` | Verbatim O-RT server events, plus beta and GPT-Live events rejected on a GA session. Uses an independent fake server: `?model=` URL, server-first `session.created`, `session.update` → `session.updated`, truncate → `truncated`. Fails closed if the server ignores the format, sends the wrong first event, the endpoint is GPT-Live, or the endpoint is invalid. |
| `internal/realtime/livews/*_test.go` | Verbatim O-LIVE events. `session.start` is byte-identical in shape to the reference example. Uses an independent fake server: no query, client-first `session.start` → `session.started`, audio, both transcripts, client delegation declined without a backend, and `session.close` → `session.closed` usage. Fails closed on a rewritten model alias, changed format, `responses` delegation, a Realtime server reply, closed-before-start, and close without `session.closed`. |
| `internal/realtime/realtimews/oob_test.go` | Out-of-band caller transcription (#113), against an independent emulator, including over a real socket: interleaving with a main agent response (audio and agent text only for the main item, exactly one `response.done` for the main response), socket rejection by `error.event_id` (no call error; the next item fails `out_of_band_unsupported` with no second request), two concurrent sessions that keep their own item and response ids, and the verbatim upstream `conversation.item.added`/`.done`, `response.created`, and `response.output_text.*` examples (`testdata/upstream`), where only user `input_audio` items are requested. Request shape (`conversation:"none"`, text only, `item_reference`, two metadata keys, no `transcription`), bounded pending set, timeout, duplicate-item suppression, rejection (`out_of_band_rejected:<code>`, then `out_of_band_unsupported`), terminal statuses, retired responses, and audio from an out-of-band response dropped. Verified only against this emulator; real endpoint support is UNVERIFIED. |
| `internal/transcript/recorder_test.go` | Out-of-band caller text on `realtime_ws` (model-derived, approximate, with provenance), failure, partial-then-failed, unresolved at close, empty text, local failures with no event id leaving no empty source id, and non-out-of-band caller text ignored. Also transcript fidelity: interrupted agent text is flagged and never trimmed or synthesized, and a one-party or unavailable transcript fails completeness. |

## 1. Telnyx Call Control and webhooks

- **Dial**: `POST /v2/calls` with `connection_id`, `to`, `from`, `command_id` (idempotency, per the `HangupRequest`/`CallRequest` description), `webhook_url`, and `stream_url` plus the bidirectional fields. `time_limit_secs` is 30..14400. `stream_establish_before_call_originate=true` so media is ready before answer. Tested in `TestDialRequestMatchesOfficialSchema`.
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
| Selected mode | `stream_bidirectional_mode=rtp`, codec = inbound codec, `target_legs=self` | T-API enums. `self` follows T-DEMO's report that the default `opposite` targets a non-existent leg on single-leg outbound calls (**EMPIRICAL third-party, UNVERIFIED**). |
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
| Interruption | Client `conversation.item.truncate{item_id,audio_end_ms}` → `conversation.item.truncated` (no text). CallHarbor sends truncate only for an identified, partly played item. It never sends `response.cancel`. | No truncate or cancel event. The client must stop playout itself: Telnyx `clear`, with the anonymous gate closed until caller speech ends. After that end edge, a stale-audio drain (`telnyx.StaleReplyGap`, `telnyx.StaleDrainMax`; live-unverified) keeps dropping unidentified audio while the stream is continuous. |
| DTMF input | Not used on either protocol. Digits are never forwarded to the model and never logged (`DTMFInput` is `Unavailable` on both). | Same as Realtime. |
| Playout events | `output_audio_buffer.*` is WebRTC/SIP only, so unavailable on WS | None |
| Delegation | n/a (realtime_ws declares exactly one function tool, `report_task_outcome` (#64, R19), with no other tools and no delegation) | `session.delegation.created`. The client answers with `session.commentary.append` ("unavailable"). No backend. |
| Usage | `response.done.response.usage` (tokens) | `session.usage.updated.usage.seconds` (cumulative). Final value in `session.closed.usage`. |
| Close | Socket close | `session.close` → `session.closed{reason,usage}`. Socket close without `session.closed` means usage is unconfirmed. |
| Limits | 60 min session | Instructions ≤16,384 tokens. Startup input ≤128 msgs / 8,192 tokens. Model, voice, format, instructions and delegation type are immutable after start. |

## 4. Transcript fidelity: findings and V1 decisions

1. **Dual-party transcription on `realtime_ws`: implemented as out-of-band model text, endpoint support UNVERIFIED (#113).**
   - The only documented transcription source for caller speech is input transcription. O-RT states it runs on a separate transcription model billed separately ("If enabled, input transcription is billed separately by the Realtime API … uses a different model and rate card"; e.g. `gpt-transcribe` $0.0045/min).
   - `.agents/PRODUCT_SCOPE.md` and `.agents/PROTOCOL_FEASIBILITY.md` §5 forbid silently enabling billable STT.
   - CallHarbor therefore never sets `audio.input.transcription`, and no `transcription` key is sent anywhere.
   - **Implemented candidate (#113):** for each completed caller audio item, the session sends one out-of-band `response.create` on the same Realtime session: `conversation:"none"`, `output_modalities:["text"]`, `input:[{type:"item_reference",id:<item>}]`, a constant transcription instruction, `max_output_tokens` 1024, and `metadata` with only `callharbor_purpose` and `callharbor_item_id`. Its audio and agent transcript events are dropped; its text is caller transcript only. Reference: https://developers.openai.com/cookbook/examples/realtime_out_of_band_transcription. No separately billed API, additional model or Telnyx add-on is used.
   - **What is verified:** only against CallHarbor's independent emulators (`internal/realtime/realtimews/oob_test.go`, `internal/app/call_transcript_test.go`, `internal/voicecall/duplex_test.go`). Real endpoint acceptance, whether the endpoint ignores or rejects the request, and extra quota use for these responses are **UNVERIFIED** and need a live check.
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
     - **Live agent attribution is local.** Live agent audio has no item ID. Its utterance number advances on each local caller-speech end edge (`internal/audio/vad.go`), and playout is accounted per that number. The attribution of agent text to audio is therefore a local guess, not provider evidence. Every Live agent turn is flagged `playout_attribution_local`, and text with no sent audio is `playout_unconfirmed`, never `not_played`. Splitting Live agent text on the provider timeline (`start_ms`) is **not done**; it is tracked in #117.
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
| R2 | Mark echo is indistinguishable for played vs. empty-queue vs. cleared, and RTP-mode mark support is not explicit (T-DEMO relies on it, T-CLAW says "Telnyx does not use mark events") | T-MS l.327-358 | Ledger classification and timeout. Needs a live check. |
| R3 | `media.track` wire values (`inbound/outbound` placeholder) | T-MS l.171 | Strict `inbound`/`outbound`. Needs a live check. |
| R4 | L16 byte order on the WS (T-DEMO reports little-endian, contrary to RFC 3551) | T-DEMO README l.321 | Pinned to LE in the dial format. Needs a live check. |
| R5 | How `stream_auth_token` reaches the WS server | T-MS (absent) | Not relied upon. |
| R6 | Whether `outbound_track` includes injected audio | T-MS, T-API | Not used. |
| R7 | `target_legs` for single-leg outbound (`self` in T-DEMO vs `both` in T-CLAW) | T-DEMO `src/telnyx/api.ts` l.46-48 | `self`. Needs a live check. |
| R8 | Valid codec × rate combinations: spec enum 8000/16000/22050/24000/48000 vs doc table 8k/16k | T-API `StreamBidirectionalSamplingRate` vs T-MS l.266-273 | Only 8k G.711 and 16k L16 are allowed. |
| R9 | `enable_reconnect` absent from T-API; `AnswerRequest` lacks some stream fields | T-API | Not sent. Reconnect defaults to on (T-MS). |
| R10 | Realtime truncate deletes "unplayed portion" (guide) vs "server-side text transcript" (reference) | O-RT | CallHarbor never relies on server text after a truncate. |
| R11 | Realtime GA G.711 sample rate not stated in the schema | O-RT, O-PY `realtime_audio_formats.py` | 8 kHz assumed, and verified by `session.updated` echo at runtime. |
| R12 | Live `session.output_audio.delta` example has `start_ms`/`end_ms`, but the schema says they are omitted on the primary WS | O-LIVE | Timing is ignored on audio. |
| R13 | Live `error.code` is a required string in the schema, but the guide mentions `null` codes | O-LIVE live-conversations | Both accepted (test). |
| R14 | Live `usage.seconds` is an integer in the reference, a float in O-PY | O-LIVE, O-PY `session_usage.py` | Parsed as float (test). |
| R15 | Live pre-start error, close codes, max session length, whether output stops immediately on barge-in | O-LIVE (absent) | Fail closed on any non-`session.started` first event. GPT-Live sends no speech-start, truncate or cancel event in the pinned fixtures, so `input_audio_buffer.speech_started` is rejected fail-closed (`livews` negative test). Realtime barge-in sends `conversation.item.truncate` for the cut item (never `response.cancel`); Live sends neither truncate nor cancel, because it has no item identity to truncate. Caller speech is detected locally (`internal/audio/vad.go`, energy VAD with an adaptive noise floor and a fixed echo bound, `EchoSuppression` 20 dB; fixture-verified and live-unverified; see §7 "VAD measurements"). Echo returning less than `EchoSuppression` dB below the agent is not gated and can self-interrupt `live_ws`; this relies on handset/network echo control. The transport stamps each local speech-start edge with its caller turn number and whether agent audio was audible at that instant, under the same lock that gates agent audio. The engine requests a cut only for an audible start, and the transport performs it only if that caller turn is still open (no end edge since), so a start that is delayed past its own end cannot cut a reply that began after the caller stopped. A performed cut sends Telnyx `clear` and closes the anonymous turn gate; the transport reopens that gate synchronously on the local speech-end edge, so a reply after the end edge is not gated by the cut itself; a stale tail is covered by the drain in Limitations, "Live stale audio". GPT-Live audio carries no item ID, so all agent audio without an ID is suppressed between the cut and the caller's speech end. Identified items stay gated per item. Signed-stream test `TestSignedStreamBargeInSuppressesStreamingLiveAudio` asserts no `media` after `clear` while the fake keeps streaming, and that audio resumes only after the detector's end edge; it fails with the gate disabled. The provider transcript is never a reopen trigger. Whether GPT-Live stops output promptly on a local cut is live-unverified. Live cut-reply audio carries no item ID, so a stale-audio drain applies after a cut. The drain and its live-unverified assumptions are described in Limitations, "Live stale audio"; see also Release blockers item 3. |
| R16 | Whether GPT-Live transcription carries any extra charge | O-LIVE pricing (silent) | Must be confirmed by the owner from billing before claiming "no extra cost". |
| R17 | Arbitrary model aliases or gateways (e.g. `gpt-live-1-codex`) | PRODUCT_SCOPE | Supported only if the handshake echoes the same model and format. Otherwise fail closed (`model alias rewritten` test). |
| R18 | Real-endpoint acceptance of out-of-band `response.create` for caller transcription (`conversation:"none"`, text-only, `item_reference`), and the extra quota it consumes (#113) | O-RT `response.create` reference, §4.1 | **UNVERIFIED.** Implemented and tested only against CallHarbor's independent emulators (`internal/realtime/realtimews/oob_test.go`, `internal/voicecall/duplex_test.go`, `internal/app/call_transcript_test.go`). Needs an owner-run billable live check before the endpoint claim is accepted. Failure is explicit: rejected, ignored, timed out, or unattributable requests flag the caller turn and make the transcript `two_party_incomplete`. Attribution heuristic: an `error` with no `error.event_id` is attributed only to the sole pending request with no response id and `error.param` empty or starting with `response`. Any other such error is an ordinary call error, which the owner should check against the live endpoint. Residual leak: a gateway that strips both the metadata echo and the `conversation_id` field makes an out-of-band response indistinguishable from an ordinary one; its audio and agent text would then reach the call. This is not detected. Limitations: the timeout runs only when a server message is read, so a silent socket stays pending until the next message or close; caller text is model-derived and approximate, with local receive timing. The live check must also confirm that errors for a CallHarbor `response.cancel` echo `error.event_id`. If one does not, and no other out-of-band request is pending, it is handled as an ordinary call error. Closing #113 does not close R18; the owner decides after the live check. Since #64, out-of-band requests carry `tools:[]` and `tool_choice:"none"`, so the session's `report_task_outcome` tool is not offered on them. The live check must confirm that the endpoint accepts those two fields on an out-of-band `response.create`. |
| R19 | Real-endpoint acceptance of the `report_task_outcome` function tool on `realtime_ws`: that `session.update` accepts `tools` and `tool_choice:"auto"`, that the model calls the tool reliably before ending the call, and that a `conversation.item.create` of type `function_call_output` is accepted without a `response.create` (#64) | O-RT function calling and `session.update` reference | **UNVERIFIED.** Implemented and tested against CallHarbor's independent emulator (`internal/realtime/realtimews/task_report_test.go`, `internal/voice/task_ack_test.go`) and through the real app wiring with fake Telnyx and fake AI endpoints (`internal/app/call_outcome_test.go`). Not run against the real endpoint. The declared schema is minimal (`type`, `properties`, `required`, `enum`, `items` only); bounds and closed-object rules are enforced by `ParseReport`. **If the real endpoint rejects `tools` in `session.update`, call setup fails for `realtime_ws`**: the tool is not optional on that path, so this is a setup risk, not only a missing-assessment risk. This is a release-gate item for the first live check, including any gateway or proxy in front of the endpoint. Other unverified points: `response.function_call_arguments.done` is also emitted for interrupted or cancelled responses (O-RT server reference, about line 7533). CallHarbor does not yet tell those apart from completed responses, so such a report is treated as usable if its arguments parse. That is an open gap, to be closed or accepted after the live check. After a tool-only response the model may stay silent until the next callee turn, which can meet the 30 s silence timeout. Owner-run billable live check required before the assessment is claimed for the real endpoint. Early media (N10): live-unverified whether carrier early media streams produce a final callee turn before answer. Storage does not count such a turn as answered when the effective reason is `no_answer` or `busy` and no answered event exists; the live check should confirm that a no-answer call cannot be judged answered. |
| R20 | Task outcome on `live_ws`: whether the GPT-Live protocol offers a way for the model to report the outcome to CallHarborMCP. The pinned `session.delegation.created` event (`internal/realtime/livews/testdata/upstream/session.delegation.created.json`) carries only an event id, an offset and a delegation id and target. It carries no task text or arguments, so there is no report to read. A backend delegation path for normal conversation is prohibited (`.agents/PRODUCT_SCOPE.md` ~63, ~74). | O-LIVE `session.delegation.created` (pinned fixture); PRODUCT_SCOPE | **PROTOCOL LIMITATION (proposed for acceptance on #64; owner confirmation pending).** GPT-Live gives the model no client-owned channel to report a result without a backend delegation, which `.agents/PRODUCT_SCOPE.md` ~63/~74 prohibit. A `live_ws` call's task outcome is `unknown` with `assessment_unsupported`, or `failed` with call-event evidence when it was never answered. It is never success or failure taken from the model's words. Model self-assessment on `live_ws` is not claimed. Revisit only if GPT-Live adds a client-owned report event; any delegation-based path needs an owner-approved scope change in its own issue. |

## 7. Simulation limits

### Barge-in measurements (emulator only)

These numbers come from loopback emulators (`telnyxfake`, the independent fake Realtime and Live servers), not from Telnyx or a live provider. They measure CallHarbor's own path: media frame in, provider event, Telnyx `clear` out. Real Telnyx `clear` latency is **unmeasured**.

Command: `mise exec -- go test -race -count=1 -run 'TestDuplexRealtimeBargeInProductionPath|TestDuplexLivePathBargeIn' -v ./internal/voicecall/`, repeated 5 times. All 5 runs passed under `-race`. All figures are from `-race` builds. The race detector slows execution, so these are not representative of a non-race build. Latencies without `-race` were not measured.

| Protocol | Metric (`BARGEIN_LATENCY` label) | n | min (ms) | max (ms) |
|---|---|---|---|---|
| `realtime_ws` | `frame->clear`: caller onset frame sent to Telnyx `clear` | 5 | 0.86 | 3.03 |
| `realtime_ws` | `provider-speech_started->clear`: provider `input_audio_buffer.speech_started` received to `clear` | 5 | 0.21 | 1.19 |
| `live_ws` | `first-barge-in-frame->clear`: first barge-in frame sent to Telnyx `clear` | 5 | 0.59 | 1.36 |

Live has no speech-start event, so its metric starts at the first barge-in frame (the onset the local detector acts on), not at a provider event. The earlier `provider-received-onset->clear` figure was removed: the fake provider's receive stamp is not ordered against the client's clear read, so its difference can be negative and is not a latency bound. Both bounds in the test (frame to clear under 500 ms) hold with wide margin on loopback.

### VAD measurements (fixtures only)

These numbers come from the detector run on recorded LibriSpeech speech, generated noise and hum, and a simulated echo path. They are **not** from a live line, a real speaker or a real Telnyx leg. The scenario and per-caller tables are copied from one run of the command in this section, at the committed constants (`EchoSuppression` 20 dB, `VADHangover` 400 ms, `EchoTail` 600 ms, `NoiseMargin` 3.0, `VADThreshold` 520). The sweep, threshold and hangover tables are copied from `scripts/vad-sweep.sh` output.

Command: `mise exec -- go test -count=1 -run TestVAD -v ./internal/voicebridge/`. It runs the `TestVADEvidence*` scenarios. The harness lives in `internal/voicebridge` because the echo scenarios need the bridge's agent-audio ledger. Each scenario logs one `VAD_EVIDENCE` line, and the scenario tests assert the bounds listed below. The sweep, threshold, hangover and `EchoTail` tables are reproduced by `scripts/vad-sweep.sh <output-dir>`, described under "Sweep: `EchoSuppression`".

Fixture set: 5 caller speakers (IDs 8297, 2086, 2035, 84 and 1988, one utterance each), 1 different-speaker agent clip (2277), 8 s white and pink noise (seeded), and 8 s 60 Hz hum. Total 398,560 bytes. Provenance, licence, levels and regeneration are in `internal/audio/testdata/vad/README.md`. Speaker sex is unverified, so speakers are described only by their estimated median F0.

Labels come from each clean clip's own energy envelope, never from the detector. Onset is measured from the labelled start, and the end latency from the labelled end. `splits` counts extra Start or End edges inside one labelled utterance. `false_onsets` counts Start edges outside every labelled region. Barge-in onsets are measured from `firstAudible`, the first caller frame at or above `VADThreshold`. That is the first frame the detector can hear, so it is the reference for barge-in delay.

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
| `barge_no_echo` | 5 | 5 | 0 | 0 | 8 | 60 / 700 | 240 / 300 |
| `barge_over_echo_erl_6dB` | 5 | 2 | 3 | 5 | 0 | 3480 / 3480 | 300 / 300 |
| `barge_over_echo_erl_9dB` | 5 | 2 | 3 | 5 | 2 | 2460 / 2460 | 300 / 300 |
| `barge_over_echo_erl_12dB` | 5 | 3 | 2 | 5 | 2 | 2460 / 2540 | 240 / 300 |
| `barge_over_echo_erl_15dB` | 5 | 5 | 0 | 0 | 8 | 40 / 380 | 240 / 300 |
| `barge_over_echo_erl_20dB` | 5 | 5 | 0 | 0 | 8 | 60 / 380 | 240 / 300 |
| `barge_over_echo_erl_30dB` | 5 | 5 | 0 | 0 | 8 | 60 / 700 | 240 / 300 |

Speech levels are set by the 90th-percentile 20 ms frame RMS. Noise is set by whole-signal RMS, and SNR is relative to the speech level. Echo is the agent clip at −24 dBFS, scaled by the return loss, delayed 300 ms (agent start 200 ms, plus 100 ms of echo path), and μ-law round-tripped.

#### Barge-in per caller

Onset in ms. For over-echo, the value is measured from `firstAudible`, and `miss` means no Start edge at all.

| Speaker | Clean, no agent (ms) | Barge-in, no echo (ms) | ERL 6 | ERL 9 | ERL 12 | ERL 15 | ERL 20 | ERL 30 |
|---|---|---|---|---|---|---|---|---|
| 8297 | 40 | 40 | 2440 | 2440 | 2440 | 40 | 40 | 40 |
| 2086 | 40 | 40 | 3460 | 2100 | 2100 | 20 | 40 | 40 |
| 2035 | 40 | 40 | miss | miss | miss | 40 | 40 | 40 |
| 84 | 40 | 40 | miss | miss | miss | 20 | 40 | 40 |
| 1988 | 360 | 360 | miss | miss | 2200 | 40 | 40 | 360 |

Asserted: barge-in with no echo must be within `evalNoEchoDelta` (100 ms) of the same caller's clean onset. Caller 1988 is slowest on its own (clean onset 360 ms). Over-echo barge-in at ERL ≥ 15 dB must be detected within 500 ms of `firstAudible`. ERL 6, 9 and 12 dB are logged, not asserted.

#### Echo only (no caller speech): false onsets

Counts of false Start edges from agent audio alone, at each agent level and ERL. The −24 dBFS row is the one the echo tolerance claim rests on. Asserted: ERL ≥ 15 dB at −24 dBFS gives no false onset (this covers `VADThreshold` and onset, not the bound). Also asserted: a louder −12 dBFS agent at ERL ≥ 20 dB gives no false onset with the bound enabled. The gate-off run gives 1 and 2 at ERL 20 and 25 dB, so this covers the bound.

| Agent level | ERL 6 | ERL 9 | ERL 12 | ERL 15 | ERL 20 | ERL 30 |
|---|---|---|---|---|---|---|
| -24 dBFS | 2 | 1 | 1 | 0 | 0 | 0 |
| -18 dBFS | — | 1 | 2 | 1 | 0 | — |
| -30 dBFS | — | 0 | 0 | 0 | 0 | — |

`—` means that level and ERL were not measured.

#### Noise floor and steady line

- Noise only (white, pink, hum), −30 dBFS: 1 false onset each. −40 and −50 dBFS: 0. These are the only noise-only levels asserted, at −40 and −50 dBFS.
- A steady 1000-RMS 60 Hz line for 30 s (`TestVADEvidenceSteadyLine`): 1 Start, 0 End. A line above `VADThreshold` is never quiet by the gate, so the floor never learns it. The detector starts once and does not end (the cost of not letting speech train its own floor).
- The same line with a reset every 750 frames (`TestVADEvidenceSteadyLine`, which calls `Bridge.ResetCallerSpeech` as `mediaserver.go` does on a forced turn end): 2 Starts for 1 reset. The detector re-arms on the same line after each forced reset, and the test asserts one re-arm per reset.

#### Pauses

Gaps between labelled speech within a clip at −30 dBFS (`TestVADEvidencePauses`), 20 ms frames, n=40: p50 3, p90 7, p99 24, max 24 frames.

#### Sweep: `EchoSuppression`

Reproduce every sweep and probe in this section with `scripts/vad-sweep.sh <output-dir>`. It copies the tree to a scratch directory, changes one constant per run (`EchoSuppression`, `VADThreshold`, `VADHangover` in `internal/audio/vad.go`; `EchoTail` in `internal/voicebridge/bridge.go`), runs `mise exec -- go test -count=1 -run TestVAD -v ./internal/voicebridge/`, and keeps each output. The working tree is not modified. A run that fails a committed assertion exits 1 and still writes its `VAD_EVIDENCE` lines: `EchoSuppression` 6, 9, 12 and 15 fail, and `VADThreshold` 300 and 700 fail.

Each row is one full run of the scenarios with only `EchoSuppression` changed, from `scripts/vad-sweep.sh`. "Differs from 200 dB" compares each value with the gate-off run (`EchoSuppression` = 200) on the quiet scenarios, the over-echo scenarios and the barge-in onsets. The max no-echo delta is the largest `barge_onset_ms − clean_onset_ms` across the five callers. The loud column is the −12 dBFS agent added to `TestVADEvidenceEchoOnlyNoFalseOnset`.

| `EchoSuppression` (dB) | Max no-echo barge-in delta (ms) | Echo-only −24 dBFS false onsets, ERL 6/9/12/15/20/30 | Over-echo detected of 5, ERL 6/9/12 | Loud echo −12 dBFS false onsets, ERL 20/25/30 | Differs from 200 dB |
|---|---|---|---|---|---|
| 6 | 2400 | 0/0/0/0/0/0 | 5/5/5 | 0/0/0 | echo-only, over-echo, barge-in onsets |
| 9 | 780 | 3/0/0/0/0/0 | 2/5/5 | 0/0/0 | echo-only, over-echo, barge-in onsets |
| 12 | 260 | 2/3/0/0/0/0 | 2/2/5 | 0/0/0 | echo-only, over-echo, barge-in onsets |
| 15 | 240 | 2/1/1/0/0/0 | 2/2/3 | 0/0/0 | echo-only, barge-in onsets |
| 16 | 80 | 2/1/1/0/0/0 | 2/2/3 | 0/0/0 | echo-only, barge-in onsets |
| 17 | 0 | 2/1/1/0/0/0 | 2/2/3 | 0/0/0 | echo-only |
| 18 | 0 | 2/1/1/0/0/0 | 2/2/3 | 0/0/0 | echo-only |
| 20 | 0 | 2/1/1/0/0/0 | 2/2/3 | 0/0/0 | echo-only |
| 24 | 0 | 2/1/1/0/0/0 | 2/2/3 | 1/0/0 | echo-only |
| 200 (gate off) | 0 | 2/1/1/0/0/0 | 2/2/3 | 1/2/0 | none |

**Choice: 20 dB.** The primary criterion is no-echo barge-in delay within `evalNoEchoDelta` (100 ms) of the clean onset. 16 dB and above meet it; 15 dB and below do not (240 ms for caller 1988, worse at lower values). 20 dB has the largest margin to the bound (0 ms). Among the values that pass, 16 and 17 and 18 dB differ from the gate-off run on echo-only or barge-in onsets, while 20 and 24 dB do not differ on the quiet metrics. 24 dB fails the loud-agent assertion (1 false onset at ERL 20 dB), so 20 dB is the only value that passes every assertion that tests the bound. The bound is 100 ms, chosen between the 80 ms of 16 dB and the 240 ms of 15 dB.

Scenario exit status from the sweep: `EchoSuppression` 6, 9, 12 and 15 fail `TestVADEvidenceBargeInNoEcho` and `TestVADEvidenceBargeInOverEcho`. `EchoSuppression` 24 and 200 fail `TestVADEvidenceEchoOnlyNoFalseOnset` (the loud-agent assertion). 16, 17, 18 and 20 pass every committed assertion.

The bound's effect is mainly on loud echo. At −24 and −30 dBFS the agent's loudest 20 ms frame is about 3600 RMS (−19.2 dBFS for the scaled p90 frame), so `reference × 10^(−20/20)` is about 360 RMS. That is below `VADThreshold` (520), so the bound never decides a quiet-agent frame. At −12 dBFS the reference is large enough for the bound to exceed `VADThreshold`: with the bound at 20 dB the loud echo gives 0 false onsets at ERL 20, 25 and 30 dB, and with the bound off (200 dB) it gives 1, 2 and 0. So the bound is the mechanism that removes loud echo onsets on these fixtures. The fixtures do not show that the bound helps at −18 dBFS: 20 dB gives the same −18 dBFS results as 200 dB (1/2/1/0 at ERL 9/12/15/20).

#### `VADThreshold` controls the echo tolerance

The threshold probe below varies only `VADThreshold`, at `EchoSuppression` 20 dB. It shows the echo tolerance at −24 dBFS is set by `VADThreshold`, not by the bound.

| `VADThreshold` | Echo-only −24 dBFS false onsets, ERL 6/9/12/15 | Echo-only −18 dBFS false onsets, ERL 9/12/15 | Over-echo detected (false onsets), ERL 6/9/12/15 | Noise-only false onsets, white −30 / hum −40 dBFS | No-echo barge-in onsets, callers 8297/2086/2035/84/1988 (ms) |
|---|---|---|---|---|---|
| 300 | 1/1/2/1 | 1/1/1 | 1 (5)/2 (5)/2 (5)/2 (5) | 1 / 1 | 40/40/40/40/40 |
| 520 (kept) | 2/1/1/0 | 1/2/1 | 2 (5)/2 (5)/3 (5)/5 (0) | 1 / 0 | 40/40/40/40/360 |
| 700 | 1/1/0/0 | 1/1/1 | 2 (5)/3 (5)/5 (0)/5 (0) | 1 / 0 | 40/220/40/40/620 |

At `VADThreshold` 300, echo at −24 dBFS gives 1 to 2 false onsets at each ERL from 6 to 15 dB, and no-echo barge-in onsets are 40 ms for every caller. At 700, no-echo barge-in onsets are 40, 220, 40, 40 and 620 ms (callers 8297, 2086, 2035, 84, 1988), and the −24 dBFS echo-only false onsets are 1, 1, 0, 0 at ERL 6, 9, 12, 15 (see the table above). 520 is kept: 300 admits echo at ERL 15 dB, and 700 delays barge-in for two callers.

#### Hangover sweep: `VADHangover`

Each row is one run with only `VADHangover` changed, at `EchoSuppression` 20 dB.

| `VADHangover` (ms) | Scenario | Splits | End p50 / max (ms) | False onsets |
|---|---|---|---|---|
| 400 (kept) | `clean_speech_-24dBFS` | 4 | 240 / 360 | 0 |
| 400 (kept) | `clean_speech_-30dBFS` | 8 | 240 / 300 | 0 |
| 400 (kept) | `clean_speech_-36dBFS` | 20 | 0 / 0 | 0 |
| 400 (kept) | `speech_over_noise-pink-seed111_snr_20dB` | 8 | 240 / 300 | 0 |
| 400 (kept) | `barge_no_echo` | 8 | 240 / 300 | 0 |
| 300 | `clean_speech_-24dBFS` | 9 | 260 / 260 | 0 |
| 300 | `clean_speech_-30dBFS` | 9 | 200 / 200 | 0 |
| 300 | `clean_speech_-36dBFS` | 23 | - / - | 0 |
| 300 | `speech_over_noise-pink-seed111_snr_20dB` | 11 | 200 / 200 | 0 |
| 300 | `barge_no_echo` | 9 | 200 / 200 | 0 |
| 250 | `clean_speech_-24dBFS` | 9 | 220 / 220 | 0 |
| 250 | `clean_speech_-30dBFS` | 12 | 160 / 160 | 0 |
| 250 | `clean_speech_-36dBFS` | 25 | - / - | 0 |
| 250 | `speech_over_noise-pink-seed111_snr_20dB` | 14 | 160 / 160 | 0 |
| 250 | `barge_no_echo` | 12 | 160 / 160 | 0 |

300 ms and 250 ms add splits on every clean-speech row (300 ms: 9 to 23; 250 ms: 9 to 25). Neither adds false onsets. 400 ms is kept because it has the fewest splits. Pause p99 is 24 frames (480 ms), so split-free turns are limited by the pause tail, not the hangover.

#### `EchoTail` sweep

`EchoTail` at 300 and 900 ms, at `EchoSuppression` 20 dB. Every `VAD_EVIDENCE` line in the scenario run is identical to the 600 ms run (`cmp` of the scenario and per-caller lines). The fixtures cannot choose `EchoTail`. 600 ms is kept as a **live-unverified** margin for real echo tails, which are not measured here.

#### `NoiseMargin` 2.0 (rejected)

Measured at the committed constants with only `NoiseMargin` set to 2.0 (`TestVADEvidenceNoiseOnly`, `TestVADEvidenceSpeechOverNoise`, exit 1):

- Pink noise at 10 dB SNR: 1 false onset (0 at 3.0).
- Pink noise at −40 dBFS: 2 false onsets (0 at 3.0).
- Pink noise at −30 dBFS: 1 false onset (1 at 3.0).

`NoiseMargin` 3.0 is kept.

#### Residuals (logged, not asserted)

- **Echo at 6–12 dB ERL, −24 dBFS:** 2, 1 and 1 false onsets, and barge-in over echo is detected by 2 of 5 callers at ERL 6 and 2 of 5 at ERL 9, 3 of 5 at ERL 12 (the bound at 20 dB does not change these). **At −18 dBFS** the bound at 20 dB gives 1, 2 and 1 false onsets at ERL 9, 12 and 15 dB, the same as the gate-off run. The bound does not remove echo at this level.
- **Quiet speech** at −36 dBFS splits into 20 edges across the five callers.
- **0 dB SNR** speech is not detected (0 of 5 for white and pink noise).
- **Speech at 10 dB SNR** is fragmented (up to 18 splits over five utterances, white noise) and one onset is late (3240 ms max, white noise).

Echo returning less than `EchoSuppression` dB below the agent is not gated and can read as speech. The fixtures show this at −18 dBFS (ERL 9, 12 and 15 dB) and at −24 dBFS (ERL 6, 9 and 12 dB). It can self-interrupt `live_ws`. This residual relies on handset and network echo control. The fixtures do not measure a real line's echo.

Assertions in `vad_scenarios_test.go`: every clean speech level detects every utterance with no false onset; speech over white and pink noise at 20 and 10 dB SNR detects every utterance with no false onset; noise at −40 and −50 dBFS gives no onset; clicks give none; no-echo barge-in is within 100 ms of clean onset; over-echo barge-in at ERL ≥ 15 dB is detected within 500 ms of `firstAudible`; echo-only at ERL ≥ 15 dB at −24 dBFS gives no onset; the steady line gives at most one Start. Onset latency, end latency, splits, pauses and residuals are logged, not asserted.

### Limitations

- **Echo returning less than `EchoSuppression` dB below the agent is not gated and can self-interrupt `live_ws`; this relies on handset/network echo control.** `EchoSuppression` is 20 dB. Echo that returns less than 20 dB below the agent reads as caller speech, and on `live_ws` (no provider speech-start) it can interrupt the agent. The fixtures show it at −18 dBFS (ERL 9, 12 and 15 dB give 1, 2 and 1 false onsets) and at −24 dBFS (ERL 6, 9 and 12 dB give 2, 1 and 1). The bound at 20 dB does not change these results. Standards: 3GPP TS 26.131 §5.7.4 requires a handset TCLw of at least 46 dB at any volume setting, and recommends 55 dB at nominal volume (V19.0.0 §6.7.4 and §7.7.4 repeat this). ITU-T G.168 §6.4.2 uses a minimum ERL of 6 dB in its tests, and covers network echo cancellers, not acoustic echo. Neither standard measures this detector's echo path, and the 20 dB value is not derived from either.
- **Live echo is unverified.** `EchoSuppression` (20 dB) and `EchoTail` (600 ms) are not measured on a real line, and the fixtures cannot choose `EchoTail`. On these fixtures the bound acts only on loud echo: at −12 dBFS it removes the onsets the gate-off run gives at ERL 20 and 25 dB. At −24 and −30 dBFS it never decides a frame, and `VADThreshold` sets the tolerance (FEASIBILITY.md §7, "VADThreshold controls the echo tolerance"). `EchoTail` is a live-unverified margin.
- **Energy VAD false onsets at low SNR.** The local detector (`internal/audio/vad.go`) is RMS-energy based with an adaptive noise floor. At 0 dB SNR, both white and pink noise hide the speech (0 of 5 detected), and noise produces onsets. At 10 dB SNR, speech is detected but fragmented, and one onset is late (3240 ms, white noise). Stationary −30 dBFS white noise, pink noise and hum each give 1 false onset, because they are above `VADThreshold` from their first frame. Real line noise, which is not stationary, is not measured. Thresholds are fixture-chosen and live-unverified.
- **Speech over steady line noise at −30 dBFS.** A stationary line at speech level reads as speech from its first frame, before the floor has learned it (see §7). A steady line above the gate is not absorbed; see Turn-length bound.
- **Clean quiet speech is fragmented.** At −36 dBFS, clean speech splits into about 4 extra edges per utterance, and onset can take 1.5 s. Quiet callers are a known residual.
- **Live stale audio (live-unverified).** GPT-Live audio carries no item ID. After a local cut the anonymous gate suppresses unidentified audio until caller speech ends. A stale-audio drain then drops unidentified audio while the cut reply's tail keeps arriving with gaps shorter than `telnyx.StaleReplyGap` (300 ms), for at most `telnyx.StaleDrainMax` (2 s) after the first reopen following the cut. A quiet gap of `StaleReplyGap` or more ends the drain, even while the gate is still closed. Residual limit: a cut reply that pauses for at least 300 ms and then resumes plays, before or after the end edge, because without an item ID it cannot be told from a new reply. This is pinned by `TestStaleTailAfterQuietGapPlaysPinned` and `TestQuietGapWhileGateClosedEndsDrainForNewReply` in `internal/telephony/telnyx/turn_test.go`. A genuine reply that begins within 300 ms of stale audio is treated as its continuation, see Early-reply clipping. Emulator tests: `TestDuplexLiveStaleCutReplyAfterEndIsDropped` (continuous tail dropped, later reply plays byte-exact), `TestShortCallerTurnsDoNotExtendStaleDrain`, `TestContinuousAnonStreamReleasedAtDrainBound`, and `TestForcedTurnEndStartsStaleDrain`. The drain rests on two live-unverified assumptions: (a) the provider sends no audio deltas, such as silence padding, while it is not producing speech; (b) a cut reply's in-flight tail arrives without a gap of `StaleReplyGap` or more. Optional live validation is tracked in #106.
- **Real Telnyx clear latency is unmeasured.** The figures above are emulator-only.
- **No answering-machine detection.** AMD is a separately billed Telnyx add-on and is prohibited, including opt-in. A voicemail greeting is treated as caller speech.
- **DTMF is not forwarded to the model and never logged.** Digits are dropped at the boundary.
- **Realtime local VAD is used only for silence accounting.** On `realtime_ws`, provider speech-start drives barge-in. The local detector only feeds the silence watchdog.
- **Early-reply clipping (live-unverified risk).** The caller's turn ends only after the local 400 ms hangover. If the provider replies before that end edge, the reply's start arrives while the anonymous gate is still closed and is dropped. New in #108: after a cut, a genuine reply that begins within `StaleReplyGap` of stale audio and streams across the end edge is treated as its continuation and dropped, for up to `StaleDrainMax` after the reopen. If the provider delivers faster than real time, the whole burst in that window is dropped. #110 did not change this. The hangover is still `VADHangover` (400 ms), and the fixture evidence supports keeping it: shorter hangovers add splits (see VAD measurements), and the caller's End edge still arrives at least 400 ms after the last speech-level frame. So a reply that begins before that End edge is still gated, and this risk is open. The behaviour is pinned by `TestEarlyReplyBeforeEndEdgeIsClipped` in `internal/telephony/telnyx/turn_test.go`, which fixes the order of reply and end edge. Whether real `live_ws` providers reply this early is unverified. This affects `live_ws` only. Realtime gates by item ID and is not affected.
- **Turn-length bound.** A caller turn the local detector never ends (stuck line noise, a media pause) is force-ended after `telnyx.MaxCallerTurn` (15 s). The gate then reopens and the detector is reset. A steady line above the gate can re-arm the detector on its next frame, which holds the call active again (see §7, "Noise floor and steady line", where one reset gives 2 Starts; `TestVADEvidenceSteadyLine` asserts one re-arm per reset). The bound therefore frees the turn gate but does not end `caller_silence` for a persistent line above the gate. A genuine turn longer than 15 s is also force-ended early, so the agent may reply into it.
- **Live overlap.** A Live reply that starts while the caller is mid-utterance is not cut, because its start edge was stamped not audible. The engine cuts only on the onset of a caller turn while agent audio is already playing.

### Release blockers (#73)

These block a release claim. They are recorded here so the release decision does not depend on the PR body.

1. **Owner-run live validation.** Tracked in #106. No live Telnyx or provider call has been made. Owner-run billable acceptance must confirm real `clear` latency, real barge-in behaviour on both protocols, and the Live cut-reply behaviour. `Live Telnyx tested` stays false until then.
2. **Live context gap.** Tracked in #107. Live has no truncate, so after a barge-in the model keeps the text it generated but the caller did not hear. The model's context therefore includes unheard text.
3. **Live stale cut-reply audio.** Resolved in #108 (emulator-verified; live-unverified) with a disclosed protocol limitation: see Limitations, "Live stale audio". A cut reply that keeps streaming through the caller's turn and across the end edge is dropped. A cut reply whose stream pauses for at least `StaleReplyGap` and then resumes, before or after the end edge, cannot be told from a new reply without an item ID, and plays.
4. **Voicemail is not handled beyond the silence timeout.** Tracked in #109. The agent may speak to an answering machine. `PRODUCT_SCOPE` requires voicemail handling. Telnyx answering machine detection (AMD) is a paid per-call add-on: "Standard answering machine detection $0.002 per call; Premium $0.0065 per call" (https://telnyx.com/pricing/voice-api, checked 2026-11-26). AMD is prohibited even as opt-in. #109 must use the configured voice model's audio understanding; #114 removed the dial-request AMD option: the dial request no longer carries AMD or any other add-on key (`TestDialBodyKeysAreExactlyAllowlisted`, `TestDialParamsHasNoAddonFields`, `TestMachineDetectionWebhookIsUnknownAfterTelephonyOnly`; app flow `TestCallFlowEndToEnd`).
5. **Early-reply clipping and VAD/echo risks.** Addressed in #110 (fixture-verified; live-unverified). The detector uses an adaptive noise floor and a fixed echo bound (`EchoSuppression`, 20 dB). On the fixtures the bound removes loud (−12 dBFS) echo onsets; at −24 and −30 dBFS the echo tolerance comes from `VADThreshold` (§7). Residuals, recorded in Limitations: early replies are still clipped, because the 400 ms hangover is unchanged; echo returning less than `EchoSuppression` dB below the agent is not gated and can self-interrupt the agent on `live_ws`, and relies on handset and network echo control; quiet callers (−36 dBFS) split into many edges and 0 dB SNR speech is not detected; and a steady line above the gate is not absorbed (see the 15 s bound). Owner-run live validation is still required before this item is closed.

### #113: implemented in #120; live check tracked as R18

`realtime_ws` requests caller text by out-of-band response (§4.1). This is implemented and verified only against CallHarbor's independent emulators. Real-endpoint acceptance and the extra quota are **UNVERIFIED** and are recorded as open risk R18, which needs an owner-run billable check. The failure mode is explicit: the caller turn is flagged and the transcript is `two_party_incomplete`, never presented as complete. `live_ws` calls produce both parties natively, but a `live_ws` "complete" transcript also depends on open R16: the owner must confirm from billing whether GPT-Live transcription costs extra.

All emulators (`telnyxfake`, the fake Realtime server and the fake Live server) are independent implementations of the **documented** behaviour. They cannot prove undocumented live behaviour (R2–R7, R15). Real first-audio latency, jitter, interruption-to-silence timing and live codec behaviour remain unmeasured until an owner-run billable acceptance call. `Live Telnyx tested` stays **false**.
