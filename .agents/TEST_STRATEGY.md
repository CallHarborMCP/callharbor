# Test strategy — production-level coverage without live Telnyx calls in CI

Tests may never call live Telnyx endpoints or incur call charges in CI. Real telephone and provider calls are optional external validation, not a release prerequisite and not a condition for autonomous completion. CI must never claim live Telnyx was verified. Automated compatibility aims to be as close as independently possible to production interfaces.

## Test levels
1. Unit/property/race tests: Go core/state machine, timestamp/codec/DTMF/media queue, segment parser, user authorization, database migration/recovery, webhook signature/replay/idempotency, final/partial recordings, retention/backup. UI unit/component tests and a11y lint.
2. Contract: **official Telnyx OpenAPI** schema, e.g. Prism for request/response shapes. Pin known working schema revision and regularly check upstream drift; do not silently let upstream changes bypass CI. Test SDK/client using captured realistic sanitized fixtures and raw signed Telnyx webhook fixtures from official examples/reference projects.
3. Independently implemented media harness (CI Docker profile): fake Telnyx Call Control server, signed event delivery, WSS client producing documented `connected/start/media/stop` audio frames, timestamps, jitter/loss/reorder, interruptions and hangups. Use established open-source reference fixtures/harness patterns from `team-telnyx/telnyx-openclaw-voice-call` and `team-telnyx/realtime-ai-demo`; DO NOT embed OpenClaw in production. Two independent fake voice servers reproduce Realtime and GPT-Live audio/session event protocols and emit deterministically varied prebuilt audio; no LLM inference.
4. Full Docker E2E: build and run **production** Go+React image with SQLite/persistent volumes, fake Call Control/media and independent fake Realtime and GPT-Live WebSocket servers on the same isolated Docker network. Perform an actual `make_call` via OAuth-protected remote MCP and assert observed real HTTP requests, WebSocket frames, bilateral decoded audio, turn interruption, truncation/clearing, recording playback/range/seek, transcript, final result, cleanup. CI asserts independent test server observations, not merely mock service returns.
5. Fault injection: adversarial webhook order/duplicate/replay, corrupted audio, dropped frames, runaway buffers, long silence, token expiration, provider disconnect, hung call billing, crash/restart, disk full, concurrent calls and retention/deletion, rate limiting and cross-user access.
6. Performance: repeated container benchmark idle, single call, multiple concurrent calls; document actual RAM peak/steady-state, CPU, per-call latency, disk and recording file size with raw evidence. No arbitrary fixed RAM threshold; regressions require explanation and optimization.
7. OAuth/MCP conformance: OAuth metadata/discovery, PKCE, invalid redirect/issuer/audience, token revocation, CSRF, consent; endpoint actual MCP client; mobile/desktop web E2E.

## Risk-proportionate test scope
- Inspect existing coverage first and reuse or extend it where it is sufficient. Scale test depth to the risk, complexity and impact of the change.
- Avoid tests of wording, scaffolding or duplicated low-value cases. Removing, consolidating or replacing redundant, obsolete, brittle or low-value tests within the authorized scope is routine and needs no owner approval, provided meaningful coverage and required gates are preserved; the PR explains what was removed and what coverage remains.
- Keep simulator self-tests to the behavior that could invalidate product evidence (auth, signed media, timing, barge-in, malformed frames); do not add separate tests for simulator helpers that product tests already exercise or for simulator-only control details such as test-control body limits.
- Test meaningful behavior, public contracts, and regression and security invariants at the smallest appropriate scope. Avoid incidental implementation details, test-double internals, speculative low-value cases, duplicated coverage across layers, and tests of test code or fixtures, unless a concrete failure would invalidate important evidence or isolation.
- Avoid unnecessary test abstractions, custom frameworks and complex fixtures. Reuse standard tools and existing fixtures. Do not add coverage quotas, test-count targets or layer ratios.
- Existing stronger requirements stay in force, including the 80% Go and React statement coverage gates in `scripts/verify-local.sh`.

## No heavyweight AI in test suite
Do not deploy CPU STT/LLM/TTS on Hetzner or in GitHub Actions for standard gates. Use real audio fixtures and a deterministic realtime protocol emulator, not AI quality testing. All test dependencies can run locally via Docker Compose test profile, ideally entirely on a GitHub Actions runner.

## Release evidence and honesty
Release qualification must show real automated contract/E2E evidence, recording media test, security boundary and OAuth results, CI green and release artifacts. The separate status `Live Telnyx tested` MUST remain false unless an actual permitted billable call was conducted; such a live call is not required for automated release qualification. Do not invent a sandbox or promise impossible verification.

## Behavioral test evidence requirements
- `tests_prove_behavior_not_presence`: 200/OK alone does not prove persistence/authorization. Test response schema AND real SQLite/app state; tests cannot mock the exact behavior under test.
- Every confirmed defect gets behavioral regression coverage of the reported failure and its boundary, judged against the acceptance criteria and expected behavior; an existing suitable test may serve. Nobody may ask for or require proof that a test fails on old or broken code (mutants or a mutation matrix, reverting working code, runs against a deliberately broken implementation); its absence is not a finding, while a concrete behavioral coverage gap is. Important failures require adversarial invalid/unauthorized/concurrent/reordered cases, not just happy paths.
- One canonical deterministic clock and unique isolated fixtures per integration/E2E run; never sleep until a real time of day or rely on external Telnyx/billable AI services. Fake Telnyx/OpenAI-compatible protocol boundaries, not the production application under test.
- The official Telnyx API schema and MCP/OAuth/OpenAPI are checked for schema validity and generated-client drift; Go/TS generated code matches contracts. Existing working tests may not be removed/replaced by fake-green snapshots.
- Full browser Playwright journey against real production Go image and SQLite: first-run, login/OIDC, user profiles, OAuth MCP call, no-answer/answered/interrupted calls, transcript/recording warning, in-browser WAV seek, history, admin/tenant isolation; 320,360,390,768,1024,1440px, themes, long strings, errors, keyboard and accessibility.
- Test the RELEASE artifact, not a mockup: real screenshots have viewport assertions; screenshot updates are independent reviewed changes. Cover blank/populated/busy/failed states, security and retention/deletion. No hidden skip flags or flaky rerun-to-green.
- Every new code layer must add its actual product tests to standard project commands/`scripts/verify-local.sh` in the introducing PR; required CI runs those commands. A release requires the real backend + frontend + contract/media/E2E harness, representative failure injection, production Docker build, backup/restore and actual CI evidence. Bootstrap-only tests cannot establish product or release readiness.
- Run the production rate, response/TTFT and memory benchmarks under deterministic bounded load and capture real measurements with resource/host details. Never invent numbers or claim live Telnyx compatibility from mocks.

## Cross-adapter voice verification

- Execute the same behavior, failure and concurrency contract suite against BOTH Realtime and GPT-Live using separate handshake, session, audio and event fixtures. Verify URL-model versus `session.start`, codec conversion, playout markers, cancellation and interruption, transcript provenance, final usage and absence of a second paid model.
- Verify existing Realtime profiles migrate safely, explicit Live selection is persisted and isolated per user, and malformed/unsupported/mismatched events or disconnects produce visible failures without hidden fallback.
- Exercise adapter boundaries with a fake additional telephony adapter or alternate voice provider. Assert the core call engine is independent of Telnyx and voice-protocol event schemas; include table-driven codec, sample-rate and clock tests and bounded-queue failures. Do not implement an additional real carrier or transport merely for tests.
- Record reproducible end-to-end first-audio and interruption latency by stage (telephony input, conversion, AI first output, playback), and separate emulator findings from unverified live-provider behavior.

## Known gaps

These gaps are inherited and are not covered by the gates above. Do not describe them as covered.

- No live Telnyx call and no ChatGPT UI connection is exercised by automated tests. `Live Telnyx tested` stays false.
- Both voice protocols are qualified against emulators only. Live provider behavior is unverified.
- Prism is named in this contract, but no Prism-based check exists in the repository.
- No property or fuzz tests exist: no `func Fuzz`, `testing/quick`, rapid or gopter usage was found.
- The TypeScript types in `web/src` (for example `web/src/calls/api.ts`) say they mirror `api/openapi.json`. No generator is in `web/package.json`, and no test compares them with the spec. The Go tests in `internal/api/openapi_test.go` read the spec.
