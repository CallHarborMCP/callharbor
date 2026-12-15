# CallHarbor — Definition of Done

This is an enduring quality and acceptance standard, not a feature list for a specific release. Authorized GitHub issues define the deliverables and acceptance criteria for each change. Product and engineering contracts define the baseline that must be preserved.

## Every change

- Meet the issue's functional acceptance criteria with actual implementation and evidence. Reuse existing code and tests, preserve unrelated behavior, and avoid unrequested scope.
- Review applicable product, architecture, API, security and UX contracts. Verify tenant isolation, authorization, input validation, persistence, failure behavior and compatibility where relevant. No silently weakened requirement or unsupported success claim.
- Use pinned project-local tooling and standard verification commands. Add meaningful behavior and regression tests in the introducing PR; exercise invalid, unauthorized, concurrent and fault cases where appropriate. No hidden skips, fake green checks, or mocks of the behavior under test.
- Independently review code for correctness, cohesion, maintainability, architecture, security and high-risk hotspots. Resolve blocking findings. Protected PR and required CI must pass for code changes; non-code changes require suitable verification.
- An issue is the unit of work. Done means: exact-head PR CI green, independent review, and green `required.yml` on the resulting `main`. No additional human gates or mandatory live paid validation are required beyond these contracts.
- Update affected product/API/operator/user documentation and authentic screenshots where behavior changes. Keep contracts and lock manifest consistent when an owner-authorized issue explicitly changes them.
- Record evidence of completion and disclose known limitations. Unmet mandatory requirements are blockers, not discretionary scope reductions.

## Integrated product quality

- Maintain working account and OAuth/MCP flows, responsive and accessible UI, secure profiles, correct autonomous call lifecycle, real outcomes, transcripts and local opt-in recording according to the product, API and security contracts.
- Verify supported telephony/voice adapter combinations through independent protocol and full production-container E2E tests, including audio, barge-in, long context, recording, transcript provenance, failure, concurrency and recovery. Keep adapter boundaries independent and prevent hidden paid fallback. Test safe profile migration, measured latency/usage, and negative capability cases.
- Maintain unit, race, integration, contract, browser/visual, security, performance and recovery coverage in required CI. Test actual Go/React/SQLite and production artifacts; no paid calls or hosted AI charges in automated tests. Distinguish simulator evidence from live provider or ChatGPT UI verification.
- Maintain the threat model, license/dependency provenance, accessibility and design evidence, documentation, backup/restore and upgrade/rollback tests. Fix release-blocking defects instead of merely documenting them.

## Release qualification

- Release qualification is defined by `RELEASE_QUALITY.md`. The qualifying candidate also needs: an issue whose authorized scope is verified as delivered, green `required.yml` on the exact candidate SHA, the documentation, screenshot and clean install/upgrade/rollback/recovery evidence required by the other contracts, and independent review of the release notes and documentation.
- Generated release notes and evidence document what shipped; they are not manually maintained planning documents.
- Release scheduling, version selection, approval and publication authorization are handled outside this repository.
