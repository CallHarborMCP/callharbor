# OpenSSF readiness — CallHarbor

**Status: not a certification.** CallHarbor has **not attained** OpenSSF Best Practices Passing or Silver, has **not registered** any Best Practices project or badge, and has **not attested** OSPS Baseline Level 1. No release, tag or GitHub Release exists, so Pre-release items cannot be met yet. Blockers are listed in [Release blockers](#release-blockers-mandatory-unmet).

## Criteria versions and repository state

| Item | Version / source | Recorded |
| --- | --- | --- |
| OpenSSF Best Practices criteria | Upstream `criteria/criteria.yml` on `coreinfrastructure/best-practices-badge` main: Passing (`0`) 43 MUST, 10 SHOULD, 14 SUGGESTED; Silver (`1`) 44 MUST, 10 SHOULD, 1 SUGGESTED | Read 2026-12-15 |
| OSPS Baseline | v2026.08.28, Level 1 (24 controls; BR-01.02 retired) — https://baseline.openssf.org/versions/2026-08-28 | Read 2026-12-15 |
| Repository state | `main` at `617615a`, plus branch `feat/90-openssf-readiness` (issue [#90](https://github.com/CallHarborMCP/callharbor/issues/90)) | 2026-12-15 |

Scope: Best Practices Passing and Silver criteria at every category, and OSPS Baseline Level 1. Gold and OSPS Levels 2–3 are out of scope.

## Status legend

- **Met**: verified in the repository or in public GitHub state on the recorded date.
- **Partial**: some evidence exists; a gap remains (named in the row).
- **Unmet**: required and not satisfied.
- **Owner**: needs a GitHub organization or repository setting, or a human attestation. Agents cannot verify or perform it. The evidence the agent could see is stated.
- **N/A**: not applicable, with the reason stated.
- **Pre-release**: satisfied only by an actual release; not yet applicable.

Release-conditional rule: a control is **Met** when the repository already provides the documentation or mechanism (for example upgrade guides, `DO-01.01`, `maintenance_or_update`). It is **Pre-release** when satisfying it requires a published artifact or release (for example release assets and checksums, `LE-02.02`, `LE-03.02`, `delivery_unsigned`). Pre-release items are not release blockers until a release is attempted.

**Category** is the criterion's own level: MUST, SHOULD or SUGGESTED. Only MUST and Level 1 controls are release blockers.

## Repository evidence, verified 2026-12-15

- Public HTTPS repository, Apache-2.0 `LICENSE`, `CONTRIBUTING.md` (DCO, testing policy), `CODE_OF_CONDUCT.md`, `GOVERNANCE.md`, `.github/SECURITY.md`.
- Private vulnerability reporting: `{"enabled":true}`.
- Branch protection on `main`: required check `required` (strict), pull request required, 0 approving reviews required, `enforce_admins` true, force pushes and deletions disabled, linear history.
- Organization: `two_factor_requirement_enabled` is `false`; `default_repository_permission` is `read`. One organization member, one repository collaborator.
- Fork pull-request approval policy: `first_time_contributors`. Default workflow token permission: `read`.
- Dependabot vulnerability alerts enabled (alerts only; Renovate performs updates). At the time of the check, alert #1 (GHSA-q7gw-24fr-5p69 / CVE-2026-128085, medium, `go.opentelemetry.io/otel/trace` below 1.47.0) was open. The otel v1.47.0 bump (#90) resolves it.
- Releases: none. Tags: none.
- Best Practices project: none registered. Scorecard runs (`.github/workflows/scorecard.yml`); the README Scorecard badge is the only external score (6.1 at `617615a`, from api.scorecard.dev). It is not a Best Practices badge.

## Summary (computed from the tables below)

| Set | Items | Met | Partial | Unmet | Owner | N/A | Pre-release |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Passing | 67 | 53 | 2 | 1 | 2 | 3 | 6 |
| Silver | 55 | 39 | 1 | 3 | 3 | 8 | 1 |
| OSPS Baseline L1 | 24 | 18 | 0 | 0 | 2 | 1 | 3 |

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
| `maintained` | MUST | Met | Commits through 2026-12-15 (617615a); one maintainer |
| `repo_public` | MUST | Met | Anonymous HTTPS access to the repository |
| `repo_track` | MUST | Met | Git history with author and timestamp |
| `repo_interim` | MUST | Met | Feature branches and pull request history on origin |
| `repo_distributed` | SUGGESTED | Met | Git |
| `version_unique` | MUST | Pre-release | No tag or GitHub Release exists; release.yml accepts only vX.Y.Z tags (#82) |
| `version_semver` | SUGGESTED | Pre-release | release.yml accepts only stable SemVer vX.Y.Z tags; no release yet |
| `version_tags` | SUGGESTED | Pre-release | release.yml requires annotated tags on main; none exist yet |
| `release_notes` | MUST | Pre-release | scripts/release-notes.sh builds notes from the annotated tag; no release yet |
| `release_notes_vulns` | MUST | Pre-release | Applies to the first release; no fixed CVE-assigned vulnerability recorded yet |
| `report_process` | MUST | Met | CONTRIBUTING.md "Reporting problems" (reproduction guidance); no issue templates |
| `report_tracker` | SHOULD | Met | GitHub Issues |
| `report_responses` | MUST | Met | No outside bug reports exist yet, so the requirement holds vacuously; re-check when reports arrive |
| `enhancement_responses` | SHOULD | Met | No outside enhancement requests exist yet, so the requirement holds vacuously; re-check when they arrive |
| `report_archive` | MUST | Met | Public GitHub Issues |
| `vulnerability_report_process` | MUST | Met | .github/SECURITY.md |
| `vulnerability_report_private` | MUST | Met | Private vulnerability reporting enabled (API returned {"enabled":true} on 2026-12-15) |
| `vulnerability_report_response` | MUST | Met | .github/SECURITY.md states a 14-day initial response; policy only, no reports yet |
| `build` | MUST | Met | go build and npm run build in scripts/verify-local.sh; Dockerfile |
| `build_common_tools` | SUGGESTED | Met | Go and Node via .mise.toml |
| `build_floss_tools` | SHOULD | Met | Go, Node, npm and Docker are FLOSS |
| `test` | MUST | Met | scripts/verify-local.sh: Go tests with -race, Vitest, Playwright, Compose E2E (full mode) |
| `test_invocation` | SHOULD | Met | README.md and CONTRIBUTING.md: scripts/verify-local.sh |
| `test_most` | SUGGESTED | Partial | Go statement coverage 83.2% with #90 (82.2% on main); Go branch coverage not measured; React branch 86.96% (reported, not gated) |
| `test_continuous_integration` | SUGGESTED | Met | .github/workflows/required.yml on push and pull_request |
| `test_policy` | MUST | Met | CONTRIBUTING.md "Testing policy" |
| `tests_are_added` | MUST | Met | All 28 feature commits on first-parent main since 2026-06-15 changed test files (path-pattern count; for e8c9d93 (#82) the test is scripts/release-notes-test.sh) |
| `tests_documented_added` | SUGGESTED | Met | CONTRIBUTING.md "Acceptable contributions" and "Testing policy" |
| `warnings` | MUST | Met | verify-local.sh: gofmt, go vet, golangci-lint (0 issues); ESLint --max-warnings 0; tsc strict |
| `warnings_fixed` | MUST | Met | Strict ESLint found a real defect in web/src/calls/detailFormat.ts; fixed with a regression test (#90) |
| `warnings_strict` | SUGGESTED | Met | Met where practical. Web: strict and stylistic typescript-eslint, eslint-plugin-security, zero warnings, tsc strict. Go: golangci-lint standard linters plus errorlint, nilerr, unconvert, predeclared, sqlclosecheck, rowserrcheck (.golangci.yml), gosec and go vet, zero issues. bodyclose, noctx and contextcheck are not enabled. A one-off run found 9 findings in production Go code (8 contextcheck, 1 noctx), not individually triaged, and about 70 in tests and simulators |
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
| `delivery_unsigned` | MUST | Pre-release | No release. release.yml publishes SHA256SUMS and GitHub attestations (.agents/RELEASE_QUALITY.md) |
| `vulnerabilities_fixed_60_days` | MUST | Met | Both advisories are fixed by the otel v1.47.0 bump (#90): GHSA-q7gw-24fr-5p69 / GO-2026-6974 / CVE-2026-128085 (otel/trace, otel/sdk), published 2026-11-13 (GitHub) and 2026-11-23 (Go vulnerability database); and GHSA-rrfc-gjm9-cgrj / GO-2026-6975 / CVE-2026-128086 (otel baggage and propagation, medium 5.3), published 2026-11-13 (GitHub) and 2026-11-23 (Go vulnerability database). No release exists, so no released version is vulnerable |
| `vulnerabilities_critical_fixed` | SHOULD | Met | No critical vulnerability is known or reported, so the requirement holds vacuously; re-check when advisories or reports arrive |
| `no_leaked_credentials` | MUST | Met | gitleaks git --log-opts=HEAD and gitleaks dir in verify-local.sh and CI: no leaks on main. One synthetic placeholder exists only on unmerged origin/feat/dev-9-telnyx-call-control |
| `static_analysis` | MUST | Met | verify-local.sh: gofmt, go vet, golangci-lint, gosec, govulncheck; ESLint and tsc |
| `static_analysis_common_vulnerabilities` | SUGGESTED | Met | gosec (Go); eslint-plugin-security recommended (web, #90) |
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
| `roles_responsibilities` | MUST | Met | GOVERNANCE.md names the sole maintainer (@bigtcze, verified 2026-12-15) and lists the maintainer responsibilities. No second maintainer exists; bus_factor stays Owner |
| `access_continuity` | MUST | Owner | No continuity plan is documented in the repository; the owner must document an arrangement with a URL and keep secrets out of the repository |
| `bus_factor` | SHOULD | Owner | One maintainer; second maintainer not named |
| `documentation_roadmap` | MUST | Met | docs/roadmap.md Direction paragraph: intent for the next year, with planned changes tracked as GitHub issues and non-goals listed (no itemized plan, dates or versions) |
| `documentation_architecture` | MUST | Met | docs/architecture.md |
| `documentation_security` | MUST | Met | docs/security/overview.md, docs/security/threat-model.md |
| `documentation_quick_start` | MUST | Met | README.md Docker Compose quickstart (source-build clean install); docs/operations/docker.md |
| `documentation_current` | MUST | Met | README.md and docs/ describe the pre-release state, including no published release |
| `documentation_achievements` | MUST | Owner | No Best Practices badge is registered or awarded, so there is no badge link to add. README links the OpenSSF Scorecard badge, which is not a Best Practices badge. Linking an awarded badge is an owner action |
| `accessibility_best_practices` | SHOULD | Met | axe checks in web/tests-e2e (admin, calls, call-detail, appearance, oauth); .agents/UX.md |
| `internationalization` | SHOULD | N/A | Public docs and UI are English; call speech language is a product setting |
| `sites_password_security` | MUST | N/A | GitHub hosts the project sites; the project runs no public site with user passwords |
| `maintenance_or_update` | MUST | Met | Upgrade and rollback procedures are documented in docs/operations/backup-restore.md (#upgrades, #rollback), the same guide as DO-01.01. No prior release exists to upgrade from, so the procedure is untested on a real release |
| `report_tracker` | MUST | Met | GitHub Issues |
| `vulnerability_report_credit` | MUST | N/A | No resolved vulnerability reports exist; .github/SECURITY.md states credit policy |
| `vulnerability_response_process` | MUST | Met | .github/SECURITY.md (response, triage, 90-day coordinated disclosure) |
| `coding_standards` | MUST | Met | CONTRIBUTING.md "Code style" names gofmt and Effective Go, typescript-eslint strict and stylistic, eslint-plugin-security |
| `coding_standards_enforced` | MUST | Met | gofmt, go vet, golangci-lint, gosec in verify-local.sh; npm run lint with --max-warnings 0 |
| `build_standard_variables` | MUST | N/A | Container build only; no native installer |
| `build_preserve_debug` | SHOULD | N/A | Container build only; no native installer |
| `build_non_recursive` | MUST | N/A | Container build only; no native installer |
| `build_repeatable` | MUST | Met | Binary and web bundle verified reproducible on 2026-12-15 (identical sha256 across independent builds with separate caches). The container image digest is not claimed bit-for-bit reproducible (layer metadata) |
| `installation_common` | MUST | Met | OCI container image run with Docker Compose (a standard container format), install and uninstall documented in docs/operations/docker.md. Published release images are Pre-release and noted in the evidence |
| `installation_standard_variables` | MUST | N/A | Container-based deployment, not a system installer |
| `installation_development_quick` | MUST | Met | README.md: mise install and verify-local.sh --quick |
| `external_dependencies` | MUST | Met | go.mod, web/package-lock.json, .mise.toml, Dockerfile digests; Renovate |
| `dependency_monitoring` | MUST | Met | Renovate (0-day vulnerability updates), Dependabot alerts, govulncheck and npm audit run in CI. Advisory response: Both advisories are fixed by the otel v1.47.0 bump (#90): GHSA-q7gw-24fr-5p69 / GO-2026-6974 / CVE-2026-128085 (otel/trace, otel/sdk), published 2026-11-13 (GitHub) and 2026-11-23 (Go vulnerability database); and GHSA-rrfc-gjm9-cgrj / GO-2026-6975 / CVE-2026-128086 (otel baggage and propagation, medium 5.3), published 2026-11-13 (GitHub) and 2026-11-23 (Go vulnerability database). No release exists, so no released version is vulnerable. Dependabot alert #1 (GHSA-q7gw-24fr-5p69) is resolved by the otel v1.47.0 bump (#90) |
| `updateable_reused_components` | MUST | Met | renovate.json covers Go modules, npm, .mise.toml, Docker and GitHub Actions; Dependency Dashboard issue #97 is open |
| `interfaces_current` | SHOULD | Met | api/openapi.json and api/mcp/tools.json are checked against the served routes and schemas by internal/api/ai_profiles_contract_test.go and internal/mcp/contract_test.go |
| `automated_integration_testing` | MUST | Met | required.yml runs on push and pull_request to main |
| `regression_tests_added50` | MUST | Met | 6 of 6 product fix commits (5edcfc6, f04b0d7, b9a0f12, 4a306b6, 4819d98, 1a21892) on first-parent main since 2026-06-15 changed test files; 2 autonomy-tooling fixes (88e3eaa, f0052c8) also changed tests, so 8 of 8 overall. Commit-title heuristic only: some fix commits are not product bugs (1a21892 is lint and coverage, f04b0d7 is test determinism), and bug fixes inside feat PRs are not counted |
| `test_statement_coverage80` | MUST | Met | Go 82.2%; React 91.7% statements, gated at 80% in web/vite.config.ts |
| `test_policy_mandated` | MUST | Met | CONTRIBUTING.md "Testing policy" (the policy is public) |
| `tests_documented_added` | MUST | Met | CONTRIBUTING.md "Acceptable contributions" and "Testing policy" |
| `warnings_strict` | MUST | Met | Met where practical. Web: strict and stylistic typescript-eslint, eslint-plugin-security, zero warnings, tsc strict. Go: golangci-lint standard linters plus errorlint, nilerr, unconvert, predeclared, sqlclosecheck, rowserrcheck (.golangci.yml), gosec and go vet, zero issues. bodyclose, noctx and contextcheck are not enabled. A one-off run found 9 findings in production Go code (8 contextcheck, 1 noctx), not individually triaged, and about 70 in tests and simulators |
| `implement_secure_design` | MUST | Met | Implementation, not an attestation: threat-model control-to-test mapping and the Saltzer and Schroeder table in docs/security/threat-model.md. know_secure_design remains Owner |
| `crypto_weaknesses` | MUST | Met | No weak default algorithms in production Go code |
| `crypto_algorithm_agility` | SHOULD | Unmet | Algorithms are fixed; the secrets format is versioned (key version) but there is no algorithm-selection mechanism |
| `crypto_credential_agility` | MUST | Partial | Master key is read from the file named by CALLHARBOR_MASTER_KEY_FILE, or from CALLHARBOR_MASTER_KEY as a fallback, outside config and code. Provider and other secrets are entered through POST /api/secrets and stored encrypted in the database (secrets table), not in separate files. The only file-based secret inputs are the master-key file and the OIDC client secret file (client_secret_file in the document named by CALLHARBOR_OIDC_CONFIG_FILE). The master key cannot be replaced: docs/operations/secrets.md says not to change or replace it until a rotation procedure ships (threat model F10). Recordings derive their keys from the same master key (HKDF), so replacing it also makes stored recordings unreadable. Gap: see Release blockers (a) |
| `crypto_used_network` | SHOULD | Met | Outbound endpoints are HTTPS/WSS; inbound TLS is terminated by the operator's proxy |
| `crypto_tls12` | SHOULD | Met | Outbound clients set MinVersion TLS 1.2 (internal/oauth/cimd.go); inbound TLS is the operator proxy's responsibility, documented in docs/operations/docker.md |
| `crypto_certificate_verification` | MUST | Met | Outbound Go TLS verifies certificates; no InsecureSkipVerify in production code |
| `crypto_verification_private` | MUST | Met | Certificates verified before any credential is sent (same outbound clients) |
| `signed_releases` | MUST | Pre-release | No release. release.yml attests artifacts with GitHub artifact attestations; verification commands in docs/operations/docker.md |
| `version_tags_signed` | SUGGESTED | Unmet | Tags are annotated; signing is not enforced (release.yml checks annotation only) |
| `input_validation` | MUST | Met | Allowlist ID checks (docs/security/threat-model.md) and negative tests listed there |
| `hardening` | SHOULD | Met | Distroless static nonroot image (Dockerfile); CSP, nosniff, frame and referrer headers (internal/server/server.go) |
| `assurance_case` | MUST | Met | docs/security/threat-model.md "Assurance case": security claims, Saltzer and Schroeder principles mapped to tests, and OWASP Top 10 (2021) mapping with residual risks |
| `static_analysis_common_vulnerabilities` | MUST | Met | gosec for Go; eslint-plugin-security for web (#90) |
| `dynamic_analysis_unsafe` | MUST | N/A | Memory-safe languages; Go -race used |

## OSPS Baseline Level 1 controls

| ID | Category | Status | Evidence / gap |
| --- | --- | --- | --- |
| `AC-01.01` | MUST | Owner | Organization two_factor_requirement_enabled is false (API 2026-12-15). Owner must enforce 2FA for all maintainers. Release blocker |
| `AC-02.01` | MUST | Owner | Organization default_repository_permission is read (API 2026-12-15). Collaborator grant policy is an owner setting; one collaborator, an admin |
| `AC-03.01` | MUST | Met | Branch protection on main (API 2026-12-15): PR required, required check `required` (strict), enforce_admins true, force pushes and deletions disabled. Verified by API, not by a test |
| `AC-03.02` | MUST | Met | Branch protection on main: allow_deletions false (API 2026-12-15) |
| `BR-01.01` | MUST | Met | .github/workflows/required.yml uses no github.event inputs in run steps; permissions contents read |
| `BR-01.03` | MUST | Met | pull_request workflows do not expose repository secrets to fork PRs; required.yml contents read. Fork PR approval policy observed as first_time_contributors (API 2026-12-15) |
| `BR-03.01` | MUST | Met | Repository, documentation and Scorecard URLs use HTTPS |
| `BR-03.02` | MUST | Pre-release | No published distribution channel yet. release.yml attests GHCR digests (.agents/RELEASE_QUALITY.md) |
| `BR-07.01` | MUST | Met | gitleaks in scripts/verify-local.sh, which the `required` CI job runs (.github/workflows/required.yml; no leaks on main, CI run 49528598502); .gitignore excludes secret patterns. No pre-commit hook; prevention is at the PR gate |
| `DO-01.01` | MUST | Met | User guides in docs/operations/ cover install, configuration, admin, AI profiles, calls, OAuth/MCP, OIDC, retention, secrets, backup and restore. Upgrades (backup-restore.md#upgrades) and rollback (backup-restore.md#rollback) are documented |
| `DO-02.01` | MUST | Met | CONTRIBUTING.md "Reporting problems" explains reporting and reproduction; GitHub Issues |
| `GV-02.01` | MUST | Met | GitHub Issues and pull requests on the repository |
| `GV-03.01` | MUST | Met | CONTRIBUTING.md "Proposing changes" |
| `LE-02.01` | MUST | Met | Apache-2.0 LICENSE (OSI-approved) |
| `LE-02.02` | MUST | Pre-release | No released assets yet. Release workflow attaches SHA256SUMS and attestations (.agents/RELEASE_QUALITY.md) |
| `LE-03.01` | MUST | Met | LICENSE at repository root |
| `LE-03.02` | MUST | Pre-release | No released assets yet; release contract requires the license in published assets |
| `QA-01.01` | MUST | Met | https://github.com/CallHarborMCP/callharbor (public, anonymous HTTPS) |
| `QA-01.02` | MUST | Met | Public git history with author and timestamp |
| `QA-02.01` | MUST | Met | go.mod and web/package.json and web/package-lock.json list direct dependencies; Renovate keeps them updated |
| `QA-04.01` | MUST | N/A | Single repository project |
| `QA-05.01` | MUST | Met | No executable binaries tracked; build outputs ignored by .gitignore |
| `QA-05.02` | MUST | Met | No compiled binaries are tracked. Three gzip files (docs/development/perf/2026-12-12-cebda26/rep-{1,2,3}/samples.csv.gz) are CSV text written by `gzip -n` in scripts/perf-compose.sh; review with zcat. PNG screenshots are Playwright captures (web/tests-e2e/__screenshots__, docs/design/screenshots). Audio fixtures in internal/audio/testdata/vad are G.711 mu-law files with provenance in their README.md (LibriSpeech, CC BY 4.0) |
| `VM-02.01` | MUST | Met | .github/SECURITY.md names the private reporting route; enabled (API {"enabled":true}, 2026-12-15) |

## Release blockers (mandatory unmet)

Every MUST or Level 1 item that is not Met, N/A or Pre-release is listed below, grouped by who can close it. Owner items are not claimed here: the owner must provide settings and attestations truthfully, and they are surfaced in final release qualification ([#78](https://github.com/CallHarborMCP/callharbor/issues/78)).

**(a) Engineering gaps (closable in the repository):**

- `crypto_credential_agility` (Silver MUST, Partial) is the one remaining Silver MUST engineering gap. There is no in-place master-key rotation (threat model F10). `docs/operations/secrets.md` says not to change or replace the master key on a server with stored secrets until a rotation procedure ships, because replacing it makes the stored secrets unreadable. Recordings derive their keys from the same master key, so replacing it also makes stored recordings unreadable.

Open SHOULD and SUGGESTED items are not blockers: `crypto_algorithm_agility` (SHOULD, Unmet), `version_tags_signed` and `dynamic_analysis_enable_assertions` (SUGGESTED, Unmet), and `test_most` and `dynamic_analysis` (SUGGESTED, Partial).

**(b) Owner settings and attestations (not claimed here)**

- Organization two-factor requirement (`AC-01.01`, Level 1, Owner): `two_factor_requirement_enabled` is `false`. Release blocker.
- Collaborator permission policy (`AC-02.01`, Level 1, Owner): the organization default is `read`; the owner confirms the policy for new collaborators.
- Secure-design knowledge (`know_secure_design`, Owner) and common vulnerability classes (`know_common_errors`, Owner): human attestations. An agent claim is not evidence.
- Second maintainer (`bus_factor`, SHOULD, Owner) and access-continuity plan (`access_continuity`, MUST, Owner): no second maintainer is named and no continuity plan is documented. The owner documents an arrangement with a URL and keeps secrets out of the repository.
- Best Practices registration and badge (`documentation_achievements`, MUST, Owner; `achieve_passing`, MUST, Unmet): no project is registered at bestpractices.dev and no Passing badge is awarded. Registration and the badge link are owner actions. The Scorecard badge does not count.

**(c) Pre-release items (satisfied only by an actual release)**

- Passing and Silver: `version_unique`, `release_notes`, `release_notes_vulns`, `delivery_unsigned`, `signed_releases`, `maintenance_or_update`.
- OSPS Level 1: `BR-03.02`, `LE-02.02`, `LE-03.02`.

No tag or GitHub Release exists. `release.yml` (#82) defines the contract, and `scripts/verify-release-artifacts.sh` checks a published release.

## Verification evidence and how to reproduce

Observed 2026-12-15 unless noted. A full local `mise exec -- bash scripts/verify-local.sh` run exited 0 on 2026-12-15 (133 and 286 Playwright tests, Compose E2E, release-candidate smoke); a later `--quick` run on the final tree passed 633 Vitest tests. The `required` CI job runs full mode on every pull request.

```sh
# Full local verification (Docker and browser E2E included)
mise exec -- bash scripts/verify-local.sh
# Last full run on 2026-12-15: exit 0. Main CI: required.yml run 49528598502

# Secret scanning
gitleaks git --log-opts=--all --no-banner .   # one historical hit, see note below
gitleaks git --log-opts=HEAD --no-banner .    # no leaks on main

# Vulnerability check
govulncheck -show verbose ./...               # no findings after the otel v1.47.0 bump

# Binary reproducibility (one-off same-host check, not a scripted CI check).
# web/static must first hold the built UI, as in the Dockerfile: scripts/build-web.sh
D=$(mktemp -d)
for i in 1 2; do C=$(mktemp -d); GOCACHE="$C" CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$D/callharbor$i" ./cmd/callharbor; rm -rf "$C"; done
sha256sum "$D/callharbor1" "$D/callharbor2"   # both d38164508ef5... on 2026-12-15

# Web bundle reproducibility (one-off; run in copies because npm run build overwrites web/dist):
# copy web/ without node_modules, link node_modules, build each copy into its own outDir, then compare
find dist -type f -exec sha256sum {} + | sort  # run in each copy; observed: index.html ee878a25..., assets/main-CTknIAjq.js 70291362..., assets/main-Bzdm-ZsN.css e39edff2...

# Regression-test evidence (commit-message based)
git log --since=2026-06-15 --first-parent main --format='%h %s' | grep -E '^[0-9a-f]+ fix' | grep -v 'fix(deps)'
git show --stat <sha>                         # confirm test files changed

# GitHub state (read-only)
gh api repos/CallHarborMCP/callharbor/private-vulnerability-reporting
gh api repos/CallHarborMCP/callharbor/branches/main/protection
gh api orgs/CallHarborMCP | jq '.two_factor_requirement_enabled, .default_repository_permission'
gh api repos/CallHarborMCP/callharbor/dependabot/alerts

# Advisory dates
curl -s https://vuln.go.dev/ID/GO-2026-6974.json | jq '.published'   # 2026-11-23
gh api graphql -f query='query{ securityAdvisory(ghsaId:"GHSA-q7gw-24fr-5p69"){ publishedAt } }'   # 2026-11-13
```

- **Binary and web reproducibility:** a one-off same-host check, not a scripted CI check. The Go binary was byte-identical across two builds with separate caches. The web bundle has three files (`index.html`, one JS and one CSS asset), identical across three independent builds. The container image digest is not claimed bit-for-bit reproducible (layer metadata).
- **Advisory dates:** GHSA-q7gw-24fr-5p69 / GO-2026-6974 was published 2026-11-13 (GitHub) and 2026-11-23 (Go vulnerability database). GHSA-rrfc-gjm9-cgrj / GO-2026-6975 was published 2026-11-13 (GitHub) and 2026-11-23 (Go vulnerability database). Both are fixed by the otel v1.47.0 bump (#90), within 60 days. No release exists, so no released version is affected.
- **Secret history:** the `--log-opts=--all` scan finds one `generic-api-key` hit in `internal/telephony/telnyx/client_test.go` at `2751ed4dad`. It is a synthetic placeholder (`KEY_test_0123456789abcdef`) that exists only on the unmerged `origin/feat/dev-9-telnyx-call-control` branch. It is not reachable from `main`, and the current code uses `"unit-test-placeholder-token" // gitleaks:allow`.
- **Coverage:** Go statement coverage 82.2% on main CI and 83.2% with #90 (local full verify-local.sh, 2026-12-15; gate 80%); internal/storage 74.0% → 80.4%. React statements 91.7% with #90 (gate 80%); React branches 86.96% reported, not gated. Go branch coverage is not measured.
- **Static analysis:** golangci-lint 2.16.0 (0 issues at the last run, with the enabled linters); a one-off run of bodyclose, noctx and contextcheck over the whole module reported 9 findings in production Go code (8 contextcheck, 1 noctx) and about 70 in tests and simulators, not triaged and not enabled; gosec 2.30.0; ESLint `--max-warnings 0` with the `strict`, `stylistic` and `eslint-plugin-security` rule sets; `tsc` strict.
- **Dependencies:** `npm audit` reports 0 vulnerabilities. GO-2026-5024 does not affect `golang.org/x/sys` v0.51.0.
