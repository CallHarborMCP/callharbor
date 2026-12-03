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
| R15 | Live pre-start error, close codes, max session length, whether output stops immediately on barge-in | O-LIVE (absent) | Fail closed on any non-`session.started` first event. GPT-Live sends no speech-start, truncate or cancel event in the pinned fixtures, so `input_audio_buffer.speech_started` is rejected fail-closed (`livews` negative test). Realtime barge-in sends `conversation.item.truncate` for the cut item (never `response.cancel`); Live sends neither truncate nor cancel, because it has no item identity to truncate. Caller speech is detected locally (`internal/audio/vad.go`, energy VAD with an adaptive noise floor and an echo gate, fixture-verified and live-unverified; see §7 "VAD measurements"). The transport stamps each local speech-start edge with its caller turn number and whether agent audio was audible at that instant, under the same lock that gates agent audio. The engine requests a cut only for an audible start, and the transport performs it only if that caller turn is still open (no end edge since), so a start that is delayed past its own end cannot cut a reply that began after the caller stopped. A performed cut sends Telnyx `clear` and closes the anonymous turn gate; the transport reopens that gate synchronously on the local speech-end edge, so a reply after the end edge is not gated by the cut itself; a stale tail is covered by the drain in Limitations, "Live stale audio". GPT-Live audio carries no item ID, so all agent audio without an ID is suppressed between the cut and the caller's speech end. Identified items stay gated per item. Signed-stream test `TestSignedStreamBargeInSuppressesStreamingLiveAudio` asserts no `media` after `clear` while the fake keeps streaming, and that audio resumes only after the detector's end edge; it fails with the gate disabled. The provider transcript is never a reopen trigger. Whether GPT-Live stops output promptly on a local cut is live-unverified. Live cut-reply audio carries no item ID, so a stale-audio drain applies after a cut. The drain and its live-unverified assumptions are described in Limitations, "Live stale audio"; see also Release blockers item 3. |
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

These numbers come from the detector run on recorded LibriSpeech speech, generated noise and hum, and a simulated echo path. They are **not** from a live line, a real speaker or a real Telnyx leg.

Command: `go test -count=1 -run 'TestVADEvidence' -v ./internal/voicebridge/`. The harness lives in `internal/voicebridge` because the echo scenarios need the bridge's agent-audio ledger. Each scenario logs one `VAD_EVIDENCE` line, and the scenario tests assert the bounds listed below.

Fixture set: 5 caller speakers (IDs 8297, 2086, 2035, 84, 1988, each one utterance), 1 different-speaker agent clip (2277), 8 s white and pink noise (seeded), and 8 s 60 Hz hum. Total 398,560 bytes. Provenance, licence, levels and regeneration are in `internal/audio/testdata/vad/README.md`. Speaker sex is unverified, so speakers are described only by estimated median F0.

Labels come from each clean clip's own energy envelope, never from the detector. Onset is measured from the labelled start, and the end latency from the labelled end. `splits` counts extra Start or End edges inside one labelled utterance. `false_onsets` counts Start edges outside every labelled region.

| Scenario | Utt. | Detected | Missed | False onsets | Splits | Onset p50 / max (ms) | End p50 / max (ms) |
|---|---|---|---|---|---|---|---|
| Clean speech −24 dBFS | 5 | 5 | 0 | 0 | 4 | 40 / 360 | 240 / 360 |
| Clean speech −30 dBFS | 5 | 5 | 0 | 0 | 8 | 60 / 700 | 240 / 300 |
| Clean speech −36 dBFS | 5 | 5 | 0 | 0 | 20 | 120 / 1500 | 0 / 0 (see note) |
| White noise 20 dB SNR | 5 | 5 | 0 | 0 | 8 | 60 / 700 | 240 / 300 |
| White noise 10 dB SNR | 5 | 5 | 0 | 0 | 18 | 100 / 3240 | 0 / 0 (see note) |
| White noise 0 dB SNR | 5 | 0 | 5 | 5 | 0 | – | – |
| Pink noise 20 dB SNR | 5 | 5 | 0 | 0 | 8 | 40 / 700 | 240 / 300 |
| Pink noise 10 dB SNR | 5 | 5 | 0 | 0 | 9 | 60 / 1480 | 260 / 300 |
| Pink noise 0 dB SNR | 5 | 0 | 5 | 5 | 0 | – | – |
| Noise only, white/pink/hum, −50 and −40 dBFS | 0 | 0 | 0 | 0 | 0 | – | – |
| Noise only, white/pink/hum, −30 dBFS | 0 | 0 | 0 | 1 each | 0 | – | – |
| Clicks 5 ms and 10 ms, every 300 ms | 0 | 0 | 0 | 0 | 0 | – | – |
| Echo only, ERL 6 dB | 0 | 0 | 0 | 0 | 0 | – | – |
| Echo only, ERL 12 dB | 0 | 0 | 0 | 0 | 0 | – | – |
| Echo only, ERL 20 dB | 0 | 0 | 0 | 0 | 0 | – | – |
| Barge-in over echo, ERL 6 dB | 1 | 1 | 0 | 0 | 2 | 60 / 60 | 300 / 300 |
| Barge-in over echo, ERL 12 dB | 1 | 1 | 0 | 0 | 2 | 60 / 60 | 300 / 300 |
| Barge-in over echo, ERL 20 dB | 1 | 1 | 0 | 0 | 0 | 2480 / 2480 | 300 / 300 |

Pause distribution (gaps between labelled speech within a clip, 20 ms frames, 5 callers at −30 dBFS, n=40): p50 3, p90 7, p99 24, max 24 frames (60, 140, 480 and 480 ms).

Notes on the table:

- **End latency is recorded only for an End edge at or after the labelled end.** An End edge that falls inside the labelled region counts as a split, not an end. `–` means no such End edge was recorded for any utterance in that scenario, so those rows give no end latency. The 0 ms at −36 dBFS is a measured End at the labelled boundary, but it sits beside 20 splits, so treat it as unreliable. Do not cite these as an end-latency bound.
- **Splits are not asserted** except where stated below. A split is one extra Start/End pair inside a single utterance and is a cause of extra `caller_silence` and turn churn, not a false onset.
- **Hangover sweep** (`VADHangover`, with other values fixed): 400 ms gives the fewest splits on clean speech at all levels. 300 ms adds 1 to 5 splits per scenario, and 250 ms adds more. 400 ms is kept. The pause p99 is 24 frames (480 ms), so 400 ms is shorter than the longest pause in this set; the pause tail, not the hangover, is the limit on split-free turns.
- **Echo tail sweep** (`EchoTail` at 300, 400, 600 and 900 ms): the fixture results are identical at every value. The fixtures cannot choose `EchoTail`. 600 ms is kept as a **live-unverified** safety margin for real echo tails, which are not measured here.
- **Echo gate ablation** (gate disabled): echo only at ERL 6 dB gives 2 false onsets, and at 12 dB gives 1. Barge-in at ERL 6 dB is missed, and at ERL 12 dB the onset moves to 2460 ms. With the gate, all of these are 0 false onsets and onset 60 ms.
- **Barge-in onset at ERL 20 dB is 2480 ms.** The −30 dBFS caller is below the echo reference plus margin at that ERL, so it is suppressed until the caller is louder than the echo. This is a physical energy limit of the gate, not a tuning failure, and it is not asserted away.
- **Noise floor**: at −30 dBFS, a stationary line (white noise, pink noise or hum) is about 1060 RMS, above the 520 absolute threshold, so it is speech-level from its first frame, before the floor has learned it. This gives 1 false onset each. The −40 and −50 dBFS cases give none, and the tests assert them.
- **Steady lines above the absolute threshold are not absorbed.** The floor learns only from frames below the gate, so a steady 1000-RMS line (60 Hz, about −30 dBFS) with no quiet lead-in never trains the floor. A probe (not a committed test) ran 1500 frames of this line: one Start, zero End, and the floor stayed unset. Resetting every 750 frames, as `telnyx.MaxCallerTurn` does, gave two Starts. So the turn is force-ended at 15 s, and the detector re-arms on the next 60 ms of that line. This is the cost of not letting speech train its own floor. The fixtures' −30 dBFS stationary noise (about 1060 RMS) is the same case, and its single false onset is the first-frame onset above.

Assertions in `vad_scenarios_test.go`: every clean speech level detects every utterance; every speech-over-noise case at 20 and 10 dB SNR detects every utterance with no false onsets; noise at −40 and −50 dBFS gives no onsets; clicks give none; echo-only at ERL ≥ 6 dB gives no onsets; barge-in at ERL ≤ 12 dB has onset ≤ 200 ms. Onset latency, end latency and splits are logged, not asserted, except where listed above. Pauses are logged only.

### Limitations

- **Echo leakage above the assumed return loss.** The echo gate assumes an echo return loss of 12 dB with a 6 dB margin (`EchoReturnLoss`, `EchoMargin`). These are assumptions, not measured line values. Agent audio that returns louder than 6 dB below the reference is treated as caller speech and can still self-interrupt the agent. The gate is energy-based, not echo cancellation, and the fixtures use a simulated echo path. The `EchoTail` of 600 ms is live-unverified.
- **Live echo is unverified.** `EchoReturnLoss`, `EchoMargin` and `EchoTail` are fixture-chosen constants. Real acoustic echo on a phone line, with its delay, filtering and nonlinear distortion, is not measured. On `live_ws`, which has no provider speech-start, agent audio that returns above the gate can still self-interrupt.
- **Energy VAD false onsets at low SNR.** The local detector (`internal/audio/vad.go`) is RMS-energy based with an adaptive noise floor. At 0 dB SNR, both white and pink noise hide the speech (0 of 5 detected), and noise produces onsets. Below about 10 dB SNR, speech is detected but fragmented and onset can take seconds. Real line noise, which is not stationary, is not measured. Thresholds are fixture-chosen and live-unverified.
- **Speech over steady line noise at −30 dBFS.** A stationary line at speech level can read as speech from its first frame (see the noise floor note above), and a steady line above the gate is not absorbed.
- **Clean quiet speech is fragmented.** At −36 dBFS, clean speech splits into about 4 extra edges per utterance, and onset can take 1.5 s. Quiet callers are a known residual.
- **Live stale audio (live-unverified).** GPT-Live audio carries no item ID. After a local cut the anonymous gate suppresses unidentified audio until caller speech ends. A stale-audio drain then drops unidentified audio while the cut reply's tail keeps arriving with gaps shorter than `telnyx.StaleReplyGap` (300 ms), for at most `telnyx.StaleDrainMax` (2 s) after the first reopen following the cut. A quiet gap of `StaleReplyGap` or more ends the drain, even while the gate is still closed. Residual limit: a cut reply that pauses for at least 300 ms and then resumes plays, before or after the end edge, because without an item ID it cannot be told from a new reply. This is pinned by `TestStaleTailAfterQuietGapPlaysPinned` and `TestQuietGapWhileGateClosedEndsDrainForNewReply` in `internal/telephony/telnyx/turn_test.go`. A genuine reply that begins within 300 ms of stale audio is treated as its continuation, see Early-reply clipping. Emulator tests: `TestDuplexLiveStaleCutReplyAfterEndIsDropped` (continuous tail dropped, later reply plays byte-exact), `TestShortCallerTurnsDoNotExtendStaleDrain`, `TestContinuousAnonStreamReleasedAtDrainBound`, and `TestForcedTurnEndStartsStaleDrain`. The drain rests on two live-unverified assumptions: (a) the provider sends no audio deltas, such as silence padding, while it is not producing speech; (b) a cut reply's in-flight tail arrives without a gap of `StaleReplyGap` or more. Optional live validation is tracked in #106.
- **Real Telnyx clear latency is unmeasured.** The figures above are emulator-only.
- **No answering-machine detection.** AMD is a separately billed Telnyx add-on and is prohibited, including opt-in. A voicemail greeting is treated as caller speech.
- **DTMF is not forwarded to the model and never logged.** Digits are dropped at the boundary.
- **Realtime local VAD is used only for silence accounting.** On `realtime_ws`, provider speech-start drives barge-in. The local detector only feeds the silence watchdog.
- **Early-reply clipping (live-unverified risk).** The caller's turn ends only after the local 400 ms hangover. If the provider replies before that end edge, the reply's start arrives while the anonymous gate is still closed and is dropped. New in #108: after a cut, a genuine reply that begins within `StaleReplyGap` of stale audio and streams across the end edge is treated as its continuation and dropped, for up to `StaleDrainMax` after the reopen. If the provider delivers faster than real time, the whole burst in that window is dropped. #110 did not change this. The hangover is still `VADHangover` (400 ms), and the fixture evidence supports keeping it: shorter hangovers add splits (see VAD measurements), and the caller's End edge still arrives at least 400 ms after the last speech-level frame. So a reply that begins before that End edge is still gated, and this risk is open. The behaviour is pinned by `TestEarlyReplyBeforeEndEdgeIsClipped` in `internal/telephony/telnyx/turn_test.go`, which fixes the order of reply and end edge. Whether real `live_ws` providers reply this early is unverified. This affects `live_ws` only. Realtime gates by item ID and is not affected.
- **Turn-length bound.** A caller turn the local detector never ends (stuck line noise, a media pause) is force-ended after `telnyx.MaxCallerTurn` (15 s). The gate then reopens. A pause in speech is then not a turn, so silence accounting resumes. A steady line that is still above the gate is not a pause: the detector re-arms on its next 60 ms and holds the call active again (see VAD measurements, "Steady lines"). The bound therefore frees the turn gate but does not end `caller_silence` for a persistent line above the gate. A genuine turn longer than 15 s is also force-ended early, so the agent may reply into it.
- **Live overlap.** A Live reply that starts while the caller is mid-utterance is not cut, because its start edge was stamped not audible. The engine cuts only on the onset of a caller turn while agent audio is already playing.

### Release blockers (#73)

These block a release claim. They are recorded here so the release decision does not depend on the PR body.

1. **Owner-run live validation.** Tracked in #106. No live Telnyx or provider call has been made. Owner-run billable acceptance must confirm real `clear` latency, real barge-in behaviour on both protocols, and the Live cut-reply behaviour. `Live Telnyx tested` stays false until then.
2. **Live context gap.** Tracked in #107. Live has no truncate, so after a barge-in the model keeps the text it generated but the caller did not hear. The model's context therefore includes unheard text.
3. **Live stale cut-reply audio.** Resolved in #108 (emulator-verified; live-unverified) with a disclosed protocol limitation: see Limitations, "Live stale audio". A cut reply that keeps streaming through the caller's turn and across the end edge is dropped. A cut reply whose stream pauses for at least `StaleReplyGap` and then resumes, before or after the end edge, cannot be told from a new reply without an item ID, and plays.
4. **Voicemail is not handled beyond the silence timeout.** Tracked in #109. The agent may speak to an answering machine. `PRODUCT_SCOPE` requires voicemail handling. Telnyx answering machine detection (AMD) is a paid per-call add-on: "Standard answering machine detection $0.002 per call; Premium $0.0065 per call" (https://telnyx.com/pricing/voice-api, checked 2026-11-26). AMD is prohibited even as opt-in. #109 must use the configured voice model's audio understanding; #114 removed the dial-request AMD option: the dial request no longer carries AMD or any other add-on key (`TestDialBodyKeysAreExactlyAllowlisted`, `TestDialParamsHasNoAddonFields`, `TestMachineDetectionWebhookIsUnknownAfterTelephonyOnly`; app flow `TestCallFlowEndToEnd`).
5. **Early-reply clipping and VAD/echo risks.** Addressed in #110 (fixture-verified; live-unverified). The detector now has an adaptive noise floor, and it gates agent echo on the bridge's agent-audio ledger (`EchoReturnLoss`, `EchoMargin`, `EchoTail`). These constants are fixture-chosen and not measured on a real line. Residuals, recorded in Limitations: early replies are still clipped, because the 400 ms hangover is unchanged; echo that returns louder than the assumed 6 dB below the reference still reads as speech and can self-interrupt the agent on `live_ws`; a barge-in at 20 dB ERL is delayed to about 2.5 s by the echo gate; quiet callers (−36 dBFS) and speech at 0 dB SNR are not detected reliably; and a steady line above the gate is not absorbed (see the 15 s bound). Owner-run live validation is still required before this item is closed.

### #113: implemented in #120; live check tracked as R18

`realtime_ws` requests caller text by out-of-band response (§4.1). This is implemented and verified only against CallHarbor's independent emulators. Real-endpoint acceptance and the extra quota are **UNVERIFIED** and are recorded as open risk R18, which needs an owner-run billable check. The failure mode is explicit: the caller turn is flagged and the transcript is `two_party_incomplete`, never presented as complete. `live_ws` calls produce both parties natively, but a `live_ws` "complete" transcript also depends on open R16: the owner must confirm from billing whether GPT-Live transcription costs extra.

All emulators (`telnyxfake`, the fake Realtime server and the fake Live server) are independent implementations of the **documented** behaviour. They cannot prove undocumented live behaviour (R2–R7, R15). Real first-audio latency, jitter, interruption-to-silence timing and live codec behaviour remain unmeasured until an owner-run billable acceptance call. `Live Telnyx tested` stays **false**.
