# OpenSSF readiness — CallHarbor

**Status: not a certification.** Nothing on this page is certified, registered, or attested. CallHarbor has **not attained** OpenSSF Best Practices Passing or Silver, has **not registered** any Best Practices project or badge, and has **not attested** OSPS Baseline Level 1. Open items are listed in [Open mandatory items](#open-mandatory-items).

## Criteria versions and repository state

| Item | Version / source | Recorded |
| --- | --- | --- |
| OpenSSF Best Practices criteria | Upstream `criteria/criteria.yml` on `coreinfrastructure/best-practices-badge` main: Passing (`0`) 43 MUST, 10 SHOULD, 14 SUGGESTED; Silver (`1`) 44 MUST, 10 SHOULD, 1 SUGGESTED | Read 2026-12-25 |
| OSPS Baseline | v2026.08.28, Level 1 (24 controls; BR-01.02 retired) — https://baseline.openssf.org/versions/2026-08-28 | Read 2026-12-25 |
| Repository state | `main` at `14be243`; releases v1.0.0, v1.1.0 and v1.2.0 (see Repository evidence) | 2026-12-25 |

Scope: Best Practices Passing and Silver criteria at every category, and OSPS Baseline Level 1. Gold and OSPS Levels 2–3 are out of scope.

## Status legend

- **Met**: verified in the repository or in public GitHub state on the recorded date.
- **Partial**: some evidence exists; a gap remains (named in the row).
- **Unmet**: required and not satisfied.
- **Owner**: needs a GitHub organization or repository setting, or a human attestation. Agents cannot verify or perform it. The evidence the agent could see is stated.
- **N/A**: not applicable, with the reason stated.
- **Pre-release**: satisfied only by an actual release. No row has this status at the recorded date, because the releases listed below exist.

Release-conditional items are evaluated against the published releases recorded in Repository evidence. A row is marked Met only where the evidence names a release, tag, asset, attestation or URL.

**Category** is the criterion's own level: MUST, SHOULD or SUGGESTED. Only MUST and Level 1 items are mandatory open items. Open SHOULD and SUGGESTED items are not mandatory; they are named in a separate sentence after the mandatory list under Open mandatory items.

## Repository evidence, verified 2026-12-25

- Public HTTPS repository, Apache-2.0 `LICENSE`, `CONTRIBUTING.md` (DCO, testing policy), `CODE_OF_CONDUCT.md`, `GOVERNANCE.md`, `.github/SECURITY.md`.
- Private vulnerability reporting: `{"enabled":true}`.
- Protection of `main` is a repository ruleset, not classic branch protection. The classic endpoint `repos/CallHarborMCP/callharbor/branches/main/protection` returns 404 ("Branch not protected"). Ruleset `main` (id 30007001) is active with no bypass actors. Its rules: deletion blocked, non-fast-forward blocked, linear history required, required status check `required` (strict), and pull request required with 0 approving reviews and required review-thread resolution. Project policy requires independent review before merge (`CONTRIBUTING.md`, "Proposing changes", item 4). The ruleset does not enforce an approving review, so this page does not claim an independent review gate on `main`.
- Organization: `two_factor_requirement_enabled` is `false`; `default_repository_permission` is `read`. One organization member; one repository collaborator (an admin).
- Fork pull-request approval policy: `first_time_contributors`. Default workflow token permission: `read`.
- Dependabot vulnerability alerts enabled (alerts only; Renovate performs updates). Alert #1 (GHSA-q7gw-24fr-5p69 / CVE-2026-128085, medium, `go.opentelemetry.io/otel/trace`) is in state `fixed`.
- Releases: `v1.0.0` (2026-12-18), `v1.1.0` (2026-12-20) and `v1.2.0` (2026-12-22, latest). All are non-draft, non-prerelease GitHub Releases from annotated tags on `main`. Tag objects `05bfa9e`, `438f84e` and `c12eba6`; commits `6fe62e2`, `d1f7a08` and `f89214b`. Each tag is an ancestor of `main`. All three tags are unsigned (`verification.reason` is `unsigned`).
- Release assets: `v1.0.0` has `compose.yaml`, `example.env`, `INSTALL.txt` and `SHA256SUMS`. `v1.1.0` and `v1.2.0` also have `release-provenance.intoto.jsonl`. No release asset is a LICENSE file. The LICENSE is in the tagged source of each release.
- Release verification, checked 2026-12-25 for each of `v1.0.0`, `v1.1.0` and `v1.2.0`: `sha256sum -c SHA256SUMS` passes. `gh attestation verify` with `--signer-workflow release.yml` and `--source-ref refs/tags/<tag>` passes for `SHA256SUMS`, `compose.yaml`, `example.env` and `INSTALL.txt`, and for the pinned image digest in `example.env`. The tag pin matters because `compose.yaml` bytes are identical across releases, so an unpinned check can match a later release's attestation. `release-provenance.intoto.jsonl` (`v1.1.0` and `v1.2.0` only) is not itself an attested subject; `gh attestation verify SHA256SUMS --bundle release-provenance.intoto.jsonl` passes for both. The digest in `example.env` matches the anonymous GHCR manifest digest for each tag.
- Pinned image digests (`example.env`): `v1.0.0` `sha256:7e4b23f2…`, `v1.1.0` `sha256:2a79b2b0…`, `v1.2.0` `sha256:22c5682b…` (also `latest`). The `v1.2.0` attestation has source digest `f89214b`, ref `refs/tags/v1.2.0` and signer `release.yml@refs/tags/v1.2.0`.
- Best Practices project: a bestpractices.dev search for CallHarbor returned no project. Scorecard API for `14be243` (2026-12-25T15:24:21Z): score 6.7. This is a Scorecard result, not a certification or a Best Practices badge.

## Summary (computed from the tables below)

| Set | Items | Met | Partial | Unmet | Owner | N/A | Pre-release |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Passing | 67 | 59 | 2 | 1 | 2 | 3 | 0 |
| Silver | 55 | 41 | 0 | 3 | 3 | 8 | 0 |
| OSPS Baseline L1 | 24 | 21 | 0 | 0 | 2 | 1 | 0 |

Category totals: Passing 43 MUST, 10 SHOULD, 14 SUGGESTED; Silver 44 MUST, 10 SHOULD, 1 SUGGESTED.

## Passing criteria

| ID | Category | Status | Evidence / gap |
| --- | --- | --- | --- |
| `description_good` | MUST | Met | README.md describes features, limits and the Compose install |
| `interact` | MUST | Met | CONTRIBUTING.md "Reporting problems" and "Proposing changes"; GitHub Issues |
| `contribution` | MUST | Met | CONTRIBUTING.md "Proposing changes" |
| `contribution_requirements` | SHOULD | Met | CONTRIBUTING.md "Acceptable contributions" |
| `floss_license` | MUST | Met | LICENSE (Apache-2.0) |
| `floss_license_osi` | SUGGESTED | Met | Apache-2.0 is OSI-approved |
| `license_location` | MUST | Met | LICENSE at repository root |
| `documentation_basics` | MUST | Met | README.md; docs/operations/*.md; docs/development/*.md |
| `documentation_interface` | MUST | Met | docs/operations/api.md (public API reference); api/openapi.json |
| `sites_https` | MUST | Met | https://github.com/CallHarborMCP/callharbor |
| `discussion` | MUST | Met | GitHub Issues enabled (has_issues true) |
| `english` | SHOULD | Met | Public docs are English (.agents/DOCUMENTATION.md) |
| `maintained` | MUST | Met | Commits through 2026-12-25 (main at `14be243`); releases through 2026-12-22; one maintainer |
| `repo_public` | MUST | Met | Anonymous HTTPS access to the repository |
| `repo_track` | MUST | Met | Git history with author and timestamp |
| `repo_interim` | MUST | Met | Feature branches and pull request history on origin |
| `repo_distributed` | SUGGESTED | Met | Git |
| `version_unique` | MUST | Met | Tags and releases `v1.0.0`, `v1.1.0`, `v1.2.0` have distinct version numbers (Repository evidence) |
| `version_semver` | SUGGESTED | Met | Tags `v1.0.0`, `v1.1.0`, `v1.2.0` are stable SemVer; release.yml accepts only `vX.Y.Z` |
| `version_tags` | SUGGESTED | Met | Git tags `v1.0.0`, `v1.1.0`, `v1.2.0` on `main` |
| `release_notes` | MUST | Met | Release notes on each GitHub Release, for example https://github.com/CallHarborMCP/callharbor/releases/tag/v1.2.0 (built by scripts/release-notes.sh) |
| `release_notes_vulns` | MUST | Met | Release notes name no advisory or CVE. Both advisories in `vulnerabilities_fixed_60_days` are fixed in otel v1.47.0, which is in go.mod at all three tags, so no shipped release contained them and none needs disclosure. Re-check when a release contains a known vulnerability |
| `report_process` | MUST | Met | CONTRIBUTING.md "Reporting problems" (reproduction guidance); no issue templates |
| `report_tracker` | SHOULD | Met | GitHub Issues |
| `report_responses` | MUST | Met | No outside bug reports exist yet, so the requirement holds vacuously; re-check when reports arrive |
| `enhancement_responses` | SHOULD | Met | No outside enhancement requests exist yet, so the requirement holds vacuously; re-check when they arrive |
| `report_archive` | MUST | Met | Public GitHub Issues |
| `vulnerability_report_process` | MUST | Met | .github/SECURITY.md |
| `vulnerability_report_private` | MUST | Met | Private vulnerability reporting enabled (API returned {"enabled":true} on 2026-12-25) |
| `vulnerability_report_response` | MUST | Met | .github/SECURITY.md states a 14-day initial response; policy only, no reports yet |
| `build` | MUST | Met | go build and npm run build in scripts/verify-local.sh; Dockerfile |
| `build_common_tools` | SUGGESTED | Met | Go and Node via .mise.toml |
| `build_floss_tools` | SHOULD | Met | Go, Node, npm and Docker are FLOSS |
| `test` | MUST | Met | scripts/verify-local.sh: Go tests with -race, Vitest, Playwright, Compose E2E (full mode) |
| `test_invocation` | SHOULD | Met | README.md and CONTRIBUTING.md: scripts/verify-local.sh |
| `test_most` | SUGGESTED | Partial | Go statement coverage 80.8%, React statement coverage 92.36% (both measured 2026-12-25; see Coverage under Verification evidence). Go branch coverage is not measured; React branch coverage 87.78% is reported, not gated |
| `test_continuous_integration` | SUGGESTED | Met | .github/workflows/required.yml on push and pull_request |
| `test_policy` | MUST | Met | CONTRIBUTING.md "Testing policy" |
| `tests_are_added` | MUST | Met | 32 of 33 `feat` commits on first-parent main since 2026-06-15 changed test files (path-pattern count). The exception is 85ba56c, which changed no test file |
| `tests_documented_added` | SUGGESTED | Met | CONTRIBUTING.md "Acceptable contributions" and "Testing policy" |
| `warnings` | MUST | Met | verify-local.sh: gofmt, go vet, golangci-lint (0 issues, observed 2026-12-25); ESLint --max-warnings 0; tsc strict |
| `warnings_fixed` | MUST | Met | Strict ESLint found a real defect in web/src/calls/detailFormat.ts; fixed with a regression test in web/src/calls/detailFormat.test.ts (observed 2026-12-15) |
| `warnings_strict` | SUGGESTED | Met | Met where practical. Web: strict and stylistic typescript-eslint, eslint-plugin-security, zero warnings, tsc strict. Go: golangci-lint standard linters plus errorlint, nilerr, unconvert, predeclared, sqlclosecheck, rowserrcheck (.golangci.yml), gosec and go vet, zero issues (observed 2026-12-25). bodyclose, noctx and contextcheck are not enabled. A one-off run found 9 findings in production Go code (8 contextcheck, 1 noctx), not individually triaged, and about 70 in tests and simulators |
| `know_secure_design` | MUST | Owner | Human attestation required; an agent claim is not evidence |
| `know_common_errors` | MUST | Owner | Human attestation required; docs/security/threat-model.md lists the classes covered |
| `crypto_published` | MUST | Met | Argon2id (golang.org/x/crypto/argon2, internal/identity/password.go); Ed25519 and AES-GCM from the Go standard library |
| `crypto_call` | SHOULD | Met | Uses golang.org/x/crypto/argon2 and Go standard crypto; no custom primitives |
| `crypto_floss` | MUST | Met | Go standard library and FLOSS modules in go.mod |
| `crypto_keylength` | MUST | Met | AES-256-GCM (internal/secrets/secrets.go, internal/recording/format.go); Ed25519 (internal/telephony/telnyx/signature.go) |
| `crypto_working` | MUST | Met | No md5, sha1, des or rc4 imports in production Go code |
| `crypto_weaknesses` | SHOULD | Met | As crypto_working |
| `crypto_pfs` | SHOULD | Met | Operator guidance: docs/operations/docker.md asks operators to configure the TLS proxy for TLS 1.2+ with ECDHE-only suites. Met as operator guidance; the proxy is not part of the product |
| `crypto_password_storage` | MUST | Met | Argon2id with a random salt (internal/identity/password.go) |
| `crypto_random` | MUST | Met | crypto/rand in production code (internal/identity/password.go, internal/app/app.go) |
| `delivery_mitm` | MUST | Met | Git over HTTPS; GitHub Actions checkout over HTTPS |
| `delivery_unsigned` | MUST | Met | Release assets are downloaded from GitHub Releases and GHCR over HTTPS. The release tags are unsigned, which is covered by `version_tags_signed` |
| `vulnerabilities_fixed_60_days` | MUST | Met | Both advisories are fixed by the otel v1.47.0 bump in go.mod: GHSA-q7gw-24fr-5p69 / GO-2026-6974 / CVE-2026-128085 (otel/trace, otel/sdk, 5.3), and GHSA-rrfc-gjm9-cgrj / GO-2026-6975 / CVE-2026-128086 (otel baggage and propagation, 5.3). Both were published 2026-11-13 (GitHub); GO-2026-6974 is dated 2026-11-23 in the Go vulnerability database. The fix is in v1.0.0, v1.1.0 and v1.2.0 |
| `vulnerabilities_critical_fixed` | SHOULD | Met | No critical vulnerability is known or reported, so the requirement holds vacuously; re-check when advisories or reports arrive |
| `no_leaked_credentials` | MUST | Met | gitleaks git --log-opts=HEAD and gitleaks dir in verify-local.sh and CI: no leaks on main. One synthetic placeholder exists only on unmerged origin/feat/dev-9-telnyx-call-control |
| `static_analysis` | MUST | Met | verify-local.sh: gofmt, go vet, golangci-lint, gosec, govulncheck; ESLint and tsc |
| `static_analysis_common_vulnerabilities` | SUGGESTED | Met | gosec (Go); eslint-plugin-security recommended (web) |
| `static_analysis_fixed` | MUST | N/A | No confirmed medium-or-higher static-analysis finding. The one low-severity defect found by strict lint (detailFormat.ts label lookup) was fixed with a test |
| `static_analysis_often` | SUGGESTED | Met | Runs on every pull request and push to main via required.yml |
| `dynamic_analysis` | SUGGESTED | Partial | Go -race tests, Playwright functional, visual and axe suites, and Compose chaos and contract E2E against the production image; no fuzzing or sanitizer runs |
| `dynamic_analysis_unsafe` | SUGGESTED | N/A | Go and TypeScript are memory-safe; Dockerfile builds with CGO_ENABLED=0 |
| `dynamic_analysis_enable_assertions` | SUGGESTED | Unmet | No assertion-enabled test or build mode is configured |
| `dynamic_analysis_fixed` | MUST | N/A | No medium+ dynamic-analysis finding recorded |

## Silver criteria

| ID | Category | Status | Evidence / gap |
| --- | --- | --- | --- |
| `achieve_passing` | MUST | Unmet | Depends on the Passing rows (Unmet and Owner items remain); no Passing badge exists |
| `contribution_requirements` | MUST | Met | CONTRIBUTING.md "Acceptable contributions" |
| `dco` | SHOULD | Met | CONTRIBUTING.md "Sign-off" (DCO 1.1, git commit -s); older commits are not signed off |
| `governance` | MUST | Met | GOVERNANCE.md (single maintainer described honestly) |
| `code_of_conduct` | MUST | Met | CODE_OF_CONDUCT.md (Contributor Covenant 2.1); enforcement via private reporting route in .github/SECURITY.md |
| `roles_responsibilities` | MUST | Met | GOVERNANCE.md names the sole maintainer (@bigtcze, verified 2026-12-25) and lists the maintainer responsibilities. No second maintainer exists; bus_factor stays Owner |
| `access_continuity` | MUST | Owner | No continuity plan is documented in the repository; the owner must document an arrangement with a URL and keep secrets out of the repository |
| `bus_factor` | SHOULD | Owner | One maintainer; second maintainer not named |
| `documentation_roadmap` | MUST | Met | docs/roadmap.md Direction paragraph: intent for the next year, with planned changes tracked as GitHub issues and non-goals listed (no itemized plan, dates or versions) |
| `documentation_architecture` | MUST | Met | docs/architecture.md |
| `documentation_security` | MUST | Met | docs/security/overview.md, docs/security/threat-model.md |
| `documentation_quick_start` | MUST | Met | README.md Docker Compose quickstart (published-release clean install, source build as the alternative); docs/operations/docker.md |
| `documentation_current` | MUST | Met | README.md and docs/ describe the published-release Compose install as primary and the source build as the alternative. Releases v1.0.0, v1.1.0 and v1.2.0 exist (Repository evidence) |
| `documentation_achievements` | MUST | Owner | No Best Practices badge is registered or awarded, so there is no badge link to add. README links the OpenSSF Scorecard badge, which is not a Best Practices badge. Linking an awarded badge is an owner action |
| `accessibility_best_practices` | SHOULD | Met | axe checks in web/tests-e2e (admin, calls, call-detail, appearance, oauth); .agents/UX.md |
| `internationalization` | SHOULD | N/A | Public docs and UI are English; call speech language is a product setting |
| `sites_password_security` | MUST | N/A | GitHub hosts the project sites; the project runs no public site with user passwords |
| `maintenance_or_update` | MUST | Met | Upgrade and rollback procedures are documented in docs/operations/backup-restore.md (#upgrades, #rollback), the same guide as DO-01.01. scripts/release-smoke.sh exercises an upgrade and a rollback of the candidate image; it has not been run against the published releases as part of this review |
| `report_tracker` | MUST | Met | GitHub Issues |
| `vulnerability_report_credit` | MUST | N/A | No resolved vulnerability reports exist; .github/SECURITY.md states credit policy |
| `vulnerability_response_process` | MUST | Met | .github/SECURITY.md (response, triage, 90-day coordinated disclosure) |
| `coding_standards` | MUST | Met | CONTRIBUTING.md "Code style" names gofmt and Effective Go, typescript-eslint strict and stylistic, eslint-plugin-security |
| `coding_standards_enforced` | MUST | Met | gofmt, go vet, golangci-lint, gosec in verify-local.sh; npm run lint with --max-warnings 0 |
| `build_standard_variables` | MUST | N/A | Container build only; no native installer |
| `build_preserve_debug` | SHOULD | N/A | Container build only; no native installer |
| `build_non_recursive` | MUST | N/A | Container build only; no native installer |
| `build_repeatable` | MUST | Met | Go binary and web bundle reproduced 2026-12-25: two builds of `main` (`14be243`) with separate caches are byte-identical for the binary (`cmp`), and two isolated web builds produce identical outputs. Commands in the reproduction block. The container image digest is not claimed bit-for-bit reproducible (layer metadata) |
| `installation_common` | MUST | Met | OCI container image run with Docker Compose (a standard container format), install and uninstall documented in docs/operations/docker.md. Published images: `v1.2.0` digest in Repository evidence |
| `installation_standard_variables` | MUST | N/A | Container-based deployment, not a system installer |
| `installation_development_quick` | MUST | Met | README.md: mise install and verify-local.sh --quick |
| `external_dependencies` | MUST | Met | go.mod, web/package-lock.json, .mise.toml, Dockerfile digests; Renovate |
| `dependency_monitoring` | MUST | Met | Renovate (0-day vulnerability updates), Dependabot alerts, dependency review on pull requests (`required.yml`), and govulncheck and npm audit in `scripts/audit-dependencies.sh`, run daily by `vulnerabilities.yml` and before a release is first published (changed from the PR gate in #297 slice 1). Both known advisories (GO-2026-6974 and GO-2026-6975) are fixed by the otel v1.47.0 bump; see `vulnerabilities_fixed_60_days`. Dependabot alert #1 (GHSA-q7gw-24fr-5p69) is in state `fixed` |
| `updateable_reused_components` | MUST | Met | renovate.json covers Go modules, npm, .mise.toml, Docker and GitHub Actions; Dependency Dashboard issue #97 is open |
| `interfaces_current` | SHOULD | Met | api/openapi.json and api/mcp/tools.json are checked against the served routes and schemas by internal/api/ai_profiles_contract_test.go and internal/mcp/contract_test.go |
| `automated_integration_testing` | MUST | Met | required.yml runs on push and pull_request to main |
| `regression_tests_added50` | MUST | Met | 19 of 25 `fix` commits (excluding `fix(deps)`) on first-parent main since 2026-06-15 changed test files. This is a commit-title heuristic: some fixes are lint, coverage or test-determinism changes rather than product bugs, and fixes inside feat PRs are not counted |
| `test_statement_coverage80` | MUST | Met | Go 80.8% and React 92.36% statements (measured 2026-12-25; see Coverage under Verification evidence), gated at 80% in scripts/verify-local.sh (Go) and web/vite.config.ts (React) |
| `test_policy_mandated` | MUST | Met | CONTRIBUTING.md "Testing policy" (the policy is public) |
| `tests_documented_added` | MUST | Met | CONTRIBUTING.md "Acceptable contributions" and "Testing policy" |
| `warnings_strict` | MUST | Met | Met where practical. Web: strict and stylistic typescript-eslint, eslint-plugin-security, zero warnings, tsc strict. Go: golangci-lint standard linters plus errorlint, nilerr, unconvert, predeclared, sqlclosecheck, rowserrcheck (.golangci.yml), gosec and go vet, zero issues (observed 2026-12-25). bodyclose, noctx and contextcheck are not enabled. A one-off run found 9 findings in production Go code (8 contextcheck, 1 noctx), not individually triaged, and about 70 in tests and simulators |
| `implement_secure_design` | MUST | Met | Implementation, not an attestation: threat-model control-to-test mapping and the Saltzer and Schroeder table in docs/security/threat-model.md. know_secure_design remains Owner |
| `crypto_weaknesses` | MUST | Met | No weak default algorithms in production Go code |
| `crypto_algorithm_agility` | SHOULD | Unmet | Algorithms are fixed; the secrets format is versioned (key version) but there is no algorithm-selection mechanism |
| `crypto_credential_agility` | MUST | Met | Master key is read from the file named by CALLHARBOR_MASTER_KEY_FILE, or from CALLHARBOR_MASTER_KEY as a fallback, outside config and code. Provider and other secrets are entered through POST /api/secrets and stored encrypted in the database (secrets table), not in separate files. The only file-based secret inputs are the master-key file and the OIDC client secret file (client_secret_file in the document named by CALLHARBOR_OIDC_CONFIG_FILE). The master key is rotated offline by `callharbor rotate-key --new-key-file`, which re-encrypts secrets and complete/partial recordings under the next key version and is resumable (docs/operations/secrets.md#rotation, threat model F10). Tests: `TestRotateMovesSecretsAndRecordingsToNewKey`, `TestRotateCrashPointsConverge`, `TestRotateRefusesResumeWithDifferentKeys`, `TestRotateRefusesUnsafeStates`, `TestRestoreAfterRotationNeedsNewKey`, `TestRunRefusesRotationMarker`, `TestRotateKeyRequiresNewKeyFile` |
| `crypto_used_network` | SHOULD | Met | Outbound endpoints are HTTPS/WSS; inbound TLS is terminated by the operator's proxy |
| `crypto_tls12` | SHOULD | Met | Outbound clients set MinVersion TLS 1.2 (internal/oauth/cimd.go); inbound TLS is the operator proxy's responsibility, documented in docs/operations/docker.md |
| `crypto_certificate_verification` | MUST | Met | Outbound Go TLS verifies certificates; no InsecureSkipVerify in production code |
| `crypto_verification_private` | MUST | Met | Certificates verified before any credential is sent (same outbound clients) |
| `signed_releases` | MUST | Met | Justification: `SHA256SUMS` and the published images of each release carry GitHub artifact attestations issued to the `release.yml` workflow at the release tag. `gh attestation verify` with `--signer-workflow` and `--source-ref refs/tags/<tag>` passes for `SHA256SUMS`, `compose.yaml`, `example.env` and `INSTALL.txt`, and for the pinned image digest, for each of `v1.0.0`, `v1.1.0` and `v1.2.0` (checked 2026-12-25; Repository evidence). For `v1.1.0` and `v1.2.0`, `release-provenance.intoto.jsonl` verifies as the bundle for `SHA256SUMS` with `--bundle`. The release tags themselves are unsigned (`version_tags_signed`). Verification commands are in docs/operations/docker.md |
| `version_tags_signed` | SUGGESTED | Unmet | Tags are annotated; signing is not enforced (release.yml checks annotation only) |
| `input_validation` | MUST | Met | Allowlist ID checks (docs/security/threat-model.md) and negative tests listed there |
| `hardening` | SHOULD | Met | Distroless static nonroot image (Dockerfile); CSP, nosniff, frame and referrer headers (internal/server/server.go) |
| `assurance_case` | MUST | Met | docs/security/threat-model.md "Assurance case": security claims, Saltzer and Schroeder principles mapped to tests, and OWASP Top 10 (2021) mapping with residual risks |
| `static_analysis_common_vulnerabilities` | MUST | Met | gosec for Go; eslint-plugin-security for web |
| `dynamic_analysis_unsafe` | MUST | N/A | Memory-safe languages; Go -race used |

## OSPS Baseline Level 1 controls

| ID | Category | Status | Evidence / gap |
| --- | --- | --- | --- |
| `AC-01.01` | MUST | Owner | Organization two_factor_requirement_enabled is false (API 2026-12-25). Owner must enforce 2FA for all maintainers |
| `AC-02.01` | MUST | Owner | Organization default_repository_permission is read (API 2026-12-25). Collaborator grant policy is an owner setting; one collaborator, an admin |
| `AC-03.01` | MUST | Met | Ruleset `main` (id 30007001, active, no bypass actors) requires a pull request and the status check `required` (strict), and blocks non-fast-forward updates. Verified by API on 2026-12-25, not by a test. Approving reviews are not required (see Repository evidence) |
| `AC-03.02` | MUST | Met | Ruleset `main` includes the `deletion` rule, so `main` cannot be deleted (API 2026-12-25) |
| `BR-01.01` | MUST | Met | .github/workflows/required.yml uses no github.event inputs in run steps; permissions contents read |
| `BR-01.03` | MUST | Met | pull_request workflows do not expose repository secrets to fork PRs; required.yml contents read. Fork PR approval policy observed as first_time_contributors (API 2026-12-25) |
| `BR-03.01` | MUST | Met | Repository, documentation and Scorecard URLs use HTTPS |
| `BR-03.02` | MUST | Met | Official channels are GitHub Releases and `ghcr.io/callharbormcp/callharbor`, both reached over TLS. The image is pinned by digest in `example.env`, and `gh attestation verify` passes for the pinned digest of `v1.0.0`, `v1.1.0` and `v1.2.0` (checked 2026-12-25) |
| `BR-07.01` | MUST | Met | gitleaks in scripts/verify-local.sh, which the `required` CI job runs (.github/workflows/required.yml; no leaks on main); .gitignore excludes secret patterns. No pre-commit hook; prevention is at the PR gate |
| `DO-01.01` | MUST | Met | User guides in docs/operations/ cover install, configuration, admin, AI profiles, calls, OAuth/MCP, OIDC, retention, secrets, backup and restore. Upgrades (backup-restore.md#upgrades) and rollback (backup-restore.md#rollback) are documented |
| `DO-02.01` | MUST | Met | CONTRIBUTING.md "Reporting problems" explains reporting and reproduction; GitHub Issues |
| `GV-02.01` | MUST | Met | GitHub Issues and pull requests on the repository |
| `GV-03.01` | MUST | Met | CONTRIBUTING.md "Proposing changes" |
| `LE-02.01` | MUST | Met | Apache-2.0 LICENSE (OSI-approved) |
| `LE-02.02` | MUST | Met | Release assets (`compose.yaml`, `example.env`, `INSTALL.txt`, provenance and checksums) are published under the Apache-2.0 license of the source (`LICENSE`), which is OSI-approved |
| `LE-03.01` | MUST | Met | LICENSE at repository root |
| `LE-03.02` | MUST | Met | The release assets are not themselves LICENSE files. The `LICENSE` file is included in the released source code for `v1.0.0`, `v1.1.0` and `v1.2.0` (tagged source, checked with `git cat-file -e <tag>:LICENSE`) |
| `QA-01.01` | MUST | Met | https://github.com/CallHarborMCP/callharbor (public, anonymous HTTPS) |
| `QA-01.02` | MUST | Met | Public git history with author and timestamp |
| `QA-02.01` | MUST | Met | go.mod and web/package.json and web/package-lock.json list direct dependencies; Renovate keeps them updated |
| `QA-04.01` | MUST | N/A | Single repository project |
| `QA-05.01` | MUST | Met | No executable binaries tracked; build outputs ignored by .gitignore |
| `QA-05.02` | MUST | Met | No compiled binaries are tracked. Three gzip files (docs/development/perf/2026-12-12-cebda26/rep-{1,2,3}/samples.csv.gz) are CSV text written by `gzip -n` in scripts/perf-compose.sh; review with zcat. PNG screenshots are Playwright captures (web/tests-e2e/__screenshots__, docs/design/screenshots). Audio fixtures in internal/audio/testdata/vad are G.711 mu-law files with provenance in their README.md (LibriSpeech, CC BY 4.0) |
| `VM-02.01` | MUST | Met | .github/SECURITY.md names the private reporting route; enabled (API {"enabled":true}, 2026-12-25) |

## Open mandatory items

Every MUST or Level 1 item that is not Met, N/A or Pre-release is listed below, grouped by who can close it. These items are open and are not claimed as met.

**(a) Engineering gaps (closable in the repository):**

- None among MUST and Level 1 items. Open SHOULD and SUGGESTED items are listed below.

Open SHOULD and SUGGESTED items: `crypto_algorithm_agility` (SHOULD, Unmet), `version_tags_signed` and `dynamic_analysis_enable_assertions` (SUGGESTED, Unmet), and `test_most` and `dynamic_analysis` (SUGGESTED, Partial).

**(b) Owner settings and attestations (not claimed here)**

- Organization two-factor requirement (`AC-01.01`, Level 1, Owner): `two_factor_requirement_enabled` is `false`.
- Collaborator permission policy (`AC-02.01`, Level 1, Owner): the organization default is `read`; the owner confirms the policy for new collaborators.
- Secure-design knowledge (`know_secure_design`, Owner) and common vulnerability classes (`know_common_errors`, Owner): human attestations. An agent claim is not evidence.
- Second maintainer (`bus_factor`, SHOULD, Owner) and access-continuity plan (`access_continuity`, MUST, Owner): no second maintainer is named and no continuity plan is documented. The owner documents an arrangement with a URL and keeps secrets out of the repository.
- Best Practices registration and badge (`documentation_achievements`, MUST, Owner; `achieve_passing`, MUST, Unmet): no project is registered at bestpractices.dev and no Passing badge is awarded. Registration and the badge link are owner actions. The Scorecard badge does not count.

**(c) Release-dependent items:** none remain Pre-release. The release rows are evaluated against `v1.0.0`, `v1.1.0` and `v1.2.0` in Repository evidence. `scripts/verify-release-artifacts.sh vX.Y.Z --check-latest` checks a published release.

## Verification evidence and how to reproduce

The commands below reproduce the checks in this page. Results are dated in the rows above and are not repeated here. The `required` CI job runs `scripts/verify-local.sh --full` on every pull request.

```sh
# Full local verification (Docker and browser E2E included)
mise install
mise exec -- bash scripts/verify-local.sh

# Secret scanning (the same two scans run in scripts/verify-local.sh)
mise exec -- gitleaks git --no-banner --exit-code 1 --log-opts=HEAD .
mise exec -- gitleaks dir --no-banner --exit-code 1 .

# Secret history beyond main. Exits 1 because of one known historical hit on an unmerged branch.
mise exec -- gitleaks git --no-banner --log-opts=--all . ; echo "exit $?"

# Vulnerability check (now part of the audit script; see docs/development/product-qualification.md)
mise run audit

# Read-only GitHub state
gh api repos/CallHarborMCP/callharbor/rulesets --jq '.[] | [.id, .name, .enforcement] | @tsv'
gh api repos/CallHarborMCP/callharbor/rules/branches/main --jq '.[].type'
gh api repos/CallHarborMCP/callharbor/private-vulnerability-reporting
gh api orgs/CallHarborMCP --jq '.two_factor_requirement_enabled, .default_repository_permission'
gh api repos/CallHarborMCP/callharbor/dependabot/alerts --jq '.[] | [.number, .state] | @tsv'

# Releases and verification (each tag, in a temporary directory)
R=CallHarborMCP/callharbor
W=release.yml
gh release list -R "$R"
for T in v1.0.0 v1.1.0 v1.2.0; do
  D=$(mktemp -d) && gh release download "$T" -R "$R" -D "$D"
  (cd "$D" && sha256sum -c SHA256SUMS)
  for F in SHA256SUMS compose.yaml example.env INSTALL.txt; do
    gh attestation verify "$D/$F" -R "$R" --signer-workflow "$R/.github/workflows/$W" --source-ref "refs/tags/$T"
  done
  if [ -f "$D/release-provenance.intoto.jsonl" ]; then
    (cd "$D" && gh attestation verify SHA256SUMS --bundle release-provenance.intoto.jsonl -R "$R" --signer-workflow "$R/.github/workflows/$W" --source-ref "refs/tags/$T")
  fi
  IMG=$(grep -oE 'sha256:[0-9a-f]{64}' "$D/example.env" | head -1)
  gh attestation verify "oci://ghcr.io/callharbormcp/callharbor@$IMG" -R "$R" --signer-workflow "$R/.github/workflows/$W" --source-ref "refs/tags/$T"
  TOK=$(curl -s "https://ghcr.io/token?scope=repository:callharbormcp/callharbor:pull" | jq -r .token)
  DIG=$(curl -sI -H "Authorization: Bearer $TOK" -H "Accept: application/vnd.oci.image.index.v1+json,application/vnd.docker.distribution.manifest.list.v2+json" "https://ghcr.io/v2/callharbormcp/callharbor/manifests/$T" | tr -d '\r' | awk -F': ' 'tolower($1)=="docker-content-digest"{print $2}')
  if [ "$DIG" = "$IMG" ]; then echo "$T: GHCR digest matches $IMG"; else echo "$T: GHCR digest MISMATCH ($DIG)"; fi
done

# Binary reproducibility: two builds with separate caches must match.
# Needs web/static built first (scripts/build-web.sh), as in the Dockerfile.
D=$(mktemp -d)
for i in 1 2; do C=$(mktemp -d); mise exec -- env GOCACHE="$C" CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$D/callharbor$i" ./cmd/callharbor; rm -rf "$C"; done
cmp "$D/callharbor1" "$D/callharbor2" && echo "identical"

# Web bundle reproducibility: build two copies of web/ into separate outDirs and compare.
# Run from the repository root (uses $PWD/web/node_modules; run npm ci in web/ first).
W=$(mktemp -d)
for i in 1 2; do
  mkdir -p "$W/copy$i"
  (cd web && tar --exclude=./node_modules --exclude=./dist --exclude=./static -cf - .) | tar -C "$W/copy$i" -xf -
  ln -s "$PWD/web/node_modules" "$W/copy$i/node_modules"
  (cd "$W/copy$i" && mise exec -- npx --no-install vite build --outDir "$W/out$i" --emptyOutDir)
  (cd "$W/out$i" && find . -type f -exec sha256sum {} + | sort) > "$W/h$i"
done
diff "$W/h1" "$W/h2" && echo "identical"

# Test-file evidence (commit-based, first-parent main since 2026-06-15)
git log --since=2026-06-15 --first-parent main --format='%h' --grep='^feat' -E | while read -r c; do
  git show --name-only --format= "$c" | grep -qE '_test\.go$|\.test\.[jt]sx?$|-test\.sh$|/tests-e2e/|^e2e/' || git log -1 --format='no test file: %h %s' "$c"
done
git log --since=2026-06-15 --first-parent main --format='%h %s' | grep -E '^[0-9a-f]+ fix' | grep -v 'fix(deps)' | { t=0; n=0; while read -r c _; do
  t=$((t+1)); git show --name-only --format= "$c" | grep -qE '_test\.go$|\.test\.[jt]sx?$|-test\.sh$|/tests-e2e/|^e2e/' && n=$((n+1))
done; echo "$n of $t fix commits changed test files"; }

# Advisory dates
curl -s https://vuln.go.dev/ID/GO-2026-6974.json | jq -r '.published'
gh api graphql -f query='query{ securityAdvisory(ghsaId:"GHSA-q7gw-24fr-5p69"){ publishedAt } }'
```

- **Binary and web reproducibility:** reproduced 2026-12-25 on the same host with the commands in the reproduction block. This is not a scripted CI check. The container image digest is not claimed bit-for-bit reproducible (layer metadata).
- **Advisories:** GHSA-q7gw-24fr-5p69 / GO-2026-6974 (published 2026-11-13 on GitHub; 2026-11-23 in the Go vulnerability database) and GHSA-rrfc-gjm9-cgrj / GO-2026-6975 (published 2026-11-13 on GitHub) are both fixed by otel v1.47.0 in go.mod at all three release tags.
- **Secret history:** `gitleaks git --log-opts=--all` reports one `generic-api-key` hit in `internal/telephony/telnyx/client_test.go` at `2751ed4dad`. It is the synthetic placeholder `KEY_test_0123456789abcdef`, reachable only from `origin/feat/dev-9-telnyx-call-control` (an unmerged branch), not from `main`. The current code uses `"unit-test-placeholder-token" // gitleaks:allow`.
- **Coverage:** measured 2026-12-25 with the full local verify-local.sh: Go statement coverage 80.8% (gate 80%), React statements 92.36% (gate 80%, `web/vite.config.ts`), React branches 87.78% (reported, not gated). Go branch coverage is not measured.
- **Pinned tool versions** (`.mise.toml`, 2026-12-25): golangci-lint 2.16.0, gosec 2.31.0, gitleaks 8.30.1, govulncheck 1.11.0. Web checks run through `npm run lint` (ESLint with `--max-warnings 0`) and `tsc` in strict mode.
- **Observed results** (dates given): golangci-lint 2.16.0 reported 0 issues with the enabled linters, and gosec 2.31.0 reported 0 issues (both 2026-12-25). A one-off run of bodyclose, noctx and contextcheck (2026-12-15) reported 9 findings in production Go code and about 70 in tests and simulators; these are not triaged and not enabled.
- **Dependencies (dated 2026-12-25, before #297 slice 1 moved the audit out of the PR gate):** `npm audit` reported 0 vulnerabilities (2026-12-25). Re-run on 2026-12-27 with `mise run audit`: govulncheck and npm audit both reported 0 vulnerabilities. GO-2026-5024 does not affect this project: it is fixed in `golang.org/x/sys` v0.44.0, and `go.mod` uses v0.51.0.
