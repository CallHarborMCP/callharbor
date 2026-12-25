# Product qualification

This is the durable guide for checking that a CallHarbor candidate is qualified. It lists the commands, what each one proves, which locked contract each requirement is verified against, and what remains unverified. It does not record run results; CI and the pull request carry those.

Canonical contracts are in `.agents/` and are not restated here. Release mechanics are in [RELEASE_QUALITY.md](../../.agents/RELEASE_QUALITY.md).

## What "qualified" means

A candidate is qualified when all of these hold for its exact commit:

1. `required.yml` is green on that commit. Its `verify` matrix runs every full-mode stage of `scripts/verify-local.sh`, and `arm64-candidate` builds, packages and smoke-tests natively on arm64.
2. The commands in the ladder below pass locally or in CI, with no skipped stage.
3. Behavior is verified by emulators and production artifacts, not by live provider calls. Simulator results are labelled as simulator results.
4. The limitations in [Disclosed limitations](#disclosed-limitations) are stated in the release notes.

Qualification does not require a live Telnyx call, a ChatGPT UI run or a paid provider call. Automated tests never make paid calls. `Live Telnyx tested` stays false unless a permitted live call was made.

## Command ladder

Run from the repository root after `mise install`.

| Command | What it proves | Docker |
| --- | --- | --- |
| `mise exec -- bash scripts/verify-local.sh --quick` | Lint, secret scan, `.agents/LOCKED_SHA256SUMS`, gofmt, vet, golangci-lint, gosec, govulncheck, Go race tests with the 80% statement gate, React lint/typecheck/unit tests with the 80% gate, npm audit, and the functional Playwright subset on local Chromium. | No |
| `mise exec -- bash scripts/verify-local.sh` | Everything in `--quick`, plus the Telnyx contract check, `compose-e2e`, `browser-e2e` and `candidate` stages below. | Yes |
| `mise exec -- bash scripts/verify-local.sh --stage compose-e2e` | The production image in Docker Compose with the independent Telnyx, Realtime and GPT-Live simulators (see [compose-e2e.md](compose-e2e.md)). | Yes |
| `mise exec -- bash scripts/verify-local.sh --stage browser-e2e` | Every Playwright project against the production image, including visual baselines and the README screenshot check (see [browser-e2e.md](browser-e2e.md)). | Yes |
| `mise exec -- bash scripts/verify-local.sh --stage candidate` | Selects the previous published release with `gh` (`scripts/select-release.sh`) and verifies it with `scripts/verify-release-artifacts.sh`. It then builds the native image from this tree, pushes it to a throwaway loopback registry, removes every local copy, and packages the registry digest reference. It runs `scripts/release-smoke.sh` twice: (a) a clean install from the digest reference; (b) a real upgrade from the previous published release to the candidate's version-tag reference, which Compose must pull. Both cover checksums, setup, login, populated data, an online backup and a restore into a fresh volume; (b) adds the offline backup, the upgrade and the rollback. Needs `gh` access to the public releases. | Yes |
| `scripts/perf-compose.sh` | Opt-in measurement of idle, single-call and concurrent-call resource use on the Compose stack. It is not a gate. See [performance.md](performance.md) for method and limits. | Yes |

`--stage` runs one stage. The `--quick` mode sets `CALLHARBOR_E2E_SKIP_BROWSER_SERVER=1`, so its browser run skips the container-based visual projects.

### Required CI

`.github/workflows/required.yml` runs on pushes to `main` and on pull requests:

- `verify (lint)`, `verify (go-test)`, `verify (web)`, `verify (compose-e2e)`, `verify (browser-e2e)` and `verify (candidate)` run the matching full-mode stages.
- `arm64-candidate` runs the same `candidate` stage on a native arm64 runner, with `GH_TOKEN` set for that step only.
- `required` fails unless every job succeeded. It is the single required check on `main`.

`verify-local.sh` compares the `verify` matrix with `FULL_STAGES` on every invocation (`check_ci_matrix`, called unconditionally), so a mismatch fails any run, including `--quick`.

`.github/workflows/scorecard.yml` runs OpenSSF Scorecard and uploads SARIF to code scanning. It is separate from `required.yml`.

## Contract coverage

Each row names the contract and the test, script or document that verifies it. Test names are the ones in the repository today. Where a contract is verified only by a simulator, the row says so.

| Contract | Verified by |
| --- | --- |
| `PRODUCT_SCOPE.md`: two roles, server-side role checks and CSRF | `TestRESTPolicyWriteNeedsAdminAndCSRF` (`internal/app/call_policy_e2e_test.go`), `TestTelephonyWritesRequireCSRF` (`internal/api`), `TestSecretAPIRequiresCSRFOnWrite` (`internal/secrets`), `e2e/boundaries_test.go` |
| `PRODUCT_SCOPE.md`: `make_call`, lifecycle, outcome, transcript | `TestJourney`, `TestJourneyNoRecord`, `TestJourneyOutcomeRefused` (`e2e/journey_test.go`, `e2e/journey_norecord_test.go`, `e2e/journey_outcome_test.go`), `TestCallFlowEndToEnd` (`internal/app/call_flow_run_test.go`) |
| `PRODUCT_SCOPE.md`: concurrency and cross-user isolation | `TestConcurrencyIsolation` (`e2e/concurrency_test.go`) |
| `PRODUCT_SCOPE.md`: no paid Telnyx add-ons (AMD) | `TestDialBodyKeysAreExactlyAllowlisted`, `TestMachineDetectionWebhookIsUnknownAfterTelephonyOnly` |
| `PRODUCT_SCOPE.md`: recordings opt-in, playback | `TestJourneyNoRecord` and `TestJourney` (`e2e/`), `TestMCPSDKGetRecordingRefusesWithoutServableAudio` (`internal/app/mcp_sdk_e2e_test.go`), `web/tests-e2e/call-detail.spec.ts` |
| `PRODUCT_SCOPE.md`: retention and deletion | `TestRetentionSweepAtStartupRemovesExpiredRecording` (`internal/app/retention_e2e_test.go`) |
| `PRODUCT_SCOPE.md`: barge-in and duplex audio (simulator) | `TestPerf` and `TestJourney` barge-in checks (`e2e/`), `TestDuplexLivePathBargeIn` (`internal/voicecall/duplex_test.go`), `TestSignedStreamBargeInSuppressesStreamingLiveAudio` (`internal/telephony/telnyx/telnyxfake/bargein_test.go`) |
| `PROTOCOL_FEASIBILITY.md`: Realtime and GPT-Live adapters | `internal/realtime/realtimews`, `internal/realtime/livews` (`TestSessionLifecycleAndTwoPartyTranscript`), `internal/transcript` (`TestLiveBothPartiesWithProvenance`), `e2e/` on both protocols |
| `PROTOCOL_FEASIBILITY.md`: outcome on `live_ws` | `assertOutcome` in `e2e/journey_post.go`: `unknown` with `assessment_unsupported` (R20) |
| `API_CONTRACT.md`: REST, `api/openapi.json` | `TestOpenAPIPathsMatchImplementedRoutes` and `TestOpenAPIErrorCodesMatchServiceTaxonomy` (`internal/api/openapi_test.go`), `e2e/` REST checks |
| `API_CONTRACT.md`: MCP tools and OAuth 2.1 | `TestMCPSDKClientListsOnlyImplementedTools` (`internal/app/mcp_sdk_e2e_test.go`), `internal/app/oauth_e2e_*_test.go`, `web/tests-e2e/oauth.spec.ts` |
| `API_CONTRACT.md`: webhook signatures and replay | `TestBadSignatureIsRejectedBeforeAnyWrite` (`internal/callstream/webhook_test.go`), `e2e/boundaries_test.go` |
| `SECURITY.md`: secrets, master key, rotation | `TestSealUsesFreshNonce`, `TestLoadMasterKeyFailsClosed` (`internal/secrets`), `TestRotateMovesSecretsAndRecordingsToNewKey`, `TestRotateCrashPointsConverge` (`internal/keyrotate`), `TestRestoreAfterRotationNeedsNewKey` (`internal/backup`) |
| `SECURITY.md`: headers, CSRF, cookies | `TestSecurityHeadersOnEveryResponse` (`internal/server`), `TestHTTPSetupLoginAndSessionCookieFlags` (`internal/identity`) |
| `SECURITY.md`: threat model | [threat-model.md](../security/threat-model.md) maps each control to its test |
| `UX.md`: responsive, accessible, production screenshots | `web/tests-e2e/visual-*.spec.ts`, `web/tests-e2e/readme.spec.ts`, `docs/design/` |
| `ARCHITECTURE.md`: one Go process, SQLite, one image | `Dockerfile`, `compose.yaml`, `scripts/e2e-compose.sh` |
| `TEST_STRATEGY.md`: contract, fault and performance levels | `scripts/update-telnyx-contract.sh --check` (full mode), `e2e/` fault scenarios, [performance.md](performance.md) |
| `DOCUMENTATION.md`: README screenshots and references | `web/tests-e2e/readme.spec.ts` (the `readme` Playwright project) |
| `CODE_QUALITY.md`: race tests and coverage | `go test -race` and the 80% gates in `verify-local.sh` `go-test` and `web` stages |
| `RELEASE_QUALITY.md`: reproducible release candidate | `candidate` stage and `arm64-candidate` job (`scripts/release-package.sh`, `scripts/release-smoke.sh`) |
| `RELEASE_QUALITY.md`: release notes | `scripts/release-notes-test.sh`, run by the `lint` stage |
| `RELEASE_QUALITY.md`: previous release selection | `scripts/select-release-test.sh`, run by the `lint` stage; `scripts/select-release.sh` is shared by `verify-local.sh` and `release.yml` |
| `DEFINITION_OF_DONE.md`: backup, restore, upgrade, rollback | `internal/backup` (`TestCreateWritesFinishedBackupWithManifest`, `TestRestoreRoundTripRestoresSecretRecordingAndTranscript`), `TestBackupRestoreRestartEndToEnd` (`internal/app/backup_restore_e2e_test.go`), `docs/operations/backup-restore.md` |
| `GUARDRAILS.md`: locked contracts unchanged | `sha256sum -c .agents/LOCKED_SHA256SUMS` in the `lint` stage |

## Publication only

Ordinary CI cannot exercise these. They run only in `.github/workflows/release.yml` when a stable `vX.Y.Z` tag is pushed on a commit already green on `main`:

- GHCR push of the multi-architecture image, and the version and `latest` tags.
- OCI labels and annotations on the image index.
- GitHub artifact attestations for the image digest and each release asset, with the exact source commit, signer workflow and tag ref.
- Anonymous pull of the digest and tags.
- GitHub Release creation.
- The `smoke` job, which runs the packaged install on native amd64 and arm64 runners.

After publication, `bash scripts/verify-release-artifacts.sh vX.Y.Z --check-latest` checks the release from a clean environment without Docker login. Its checks are those listed in [RELEASE_QUALITY.md](../../.agents/RELEASE_QUALITY.md#post-publication-verification). The script also checks anonymous pull and the index annotations, described below.

`release-smoke.sh --previous DIR` takes a verified published package directory. The candidate stage and `arm64-candidate` use the previous published release, so they check a version-to-version upgrade of the candidate build. The published image itself is checked only in `release.yml`, and only when an earlier published release exists. The schema and Compose checks are only as strong as the releases they are run against: where two releases share a schema version and `compose.yaml`, the upgrade does not exercise a migration or a Compose change.

Cross-compiled multi-platform `buildx` output is also checked only in `release.yml`. CI builds each architecture natively.

### Anonymous pull and annotations

`scripts/verify-release-artifacts.sh` checks anonymous pull with a pull-only token and no credentials. It also checks that the index annotations `org.opencontainers.image.version`, `org.opencontainers.image.revision` and `org.opencontainers.image.source` match the tag, the tagged commit and this repository.

The `publish` job of `release.yml` runs a similar anonymous check before it publishes the GitHub Release, in the step "Check anonymous GHCR readability before publication". The step logs out of GHCR, then runs `docker buildx imagetools inspect` on the digest, the version tag and, for the highest release, `latest`. The release is created as a draft earlier in the job, and it stays a draft if any inspect fails.

A failure can mean the package is not public. Other registry errors also fail the step. If the package is not public, an organization owner or package admin sets it to Public in the [package settings](https://github.com/orgs/CallHarborMCP/packages/container/callharbor/settings) (Danger Zone → Change visibility → Public). The organization's Packages settings must allow public packages, and a public package cannot be made private again. Then:

- Re-run the failed jobs of the same workflow run. Do not create a new tag.
- If the `release-notes` artifact has expired (it is kept 7 days), re-run all jobs instead.

## Disclosed limitations

- **Live GPT-Live outcome.** The task outcome on `live_ws` is `unknown` with `assessment_unsupported`. GPT-Live gives the model no client-owned report channel without a backend delegation path, and the product scope excludes a mandatory or silently enabled one (FEASIBILITY R20).
- **Voicemail on `live_ws`.** `live_ws` has no voicemail end. On `live_ws` the model is instructed to follow the brief's voicemail instruction and then stop speaking (live-unverified, R21). A voicemail call then ends on `caller_silence`, or runs until `max_duration` if the model or the mailbox keeps producing audio. The emulator test `TestDuplexLiveVoicemailThenSilenceEnds` is simulated, not model evidence. FEASIBILITY release blocker 4 is closed as an owner-approved limitation under [issue #165](https://github.com/CallHarborMCP/callharbor/issues/165). On `realtime_ws` the voice model may report voicemail, but real-model recognition is unverified (FEASIBILITY R21).
- **Live provider behavior.** Realtime and GPT-Live behavior is verified against CallHarbor's own independent emulators. Real-endpoint acceptance, real Telnyx media behavior, and real `clear` and interruption latency are unverified. [FEASIBILITY.md](../protocol/FEASIBILITY.md) lists each one.
- **Simulator scope.** Emulators are not provider certification, and their results are not capacity or network measurements. [performance.md](performance.md) states what the perf numbers exclude.
- **Key-file permissions** are not checked by the application (threat model F3).
- **Recording quota** and per-user limits are not implemented (threat model F2).

## Owner-only actions

These are not verified by any command in this repository. The status and evidence are in [openssf-readiness.md](../security/openssf-readiness.md):

- Enforce two-factor authentication for the GitHub organization (`AC-01.01`, open).
- Confirm the collaborator permission policy (`AC-02.01`).
- Human attestations for secure design and common vulnerability classes (`know_secure_design`, `know_common_errors`).
- A second maintainer and an access-continuity arrangement (`bus_factor`, `access_continuity`).
- Registering the project at bestpractices.dev and linking an awarded badge (`documentation_achievements`). The Scorecard badge does not count.

## Master-key rotation

If the master key must change, use the offline `callharbor rotate-key` procedure in [secrets.md](../operations/secrets.md#rotation). It re-encrypts secrets and complete or partial recordings under the next key version, and it resumes from a marker after an interruption. Take a backup before and after rotating.

## Related

- [Compose E2E](compose-e2e.md): topology, scenarios, and what the suite does not verify.
- [Browser E2E](browser-e2e.md): Playwright projects and visual baselines.
- [Emulator performance](performance.md): measured numbers and their limits.
- [Threat model](../security/threat-model.md) and [OpenSSF readiness](../security/openssf-readiness.md).
- [Backup, restore and upgrades](../operations/backup-restore.md).
