# Contributing to CallHarbor

Thank you for considering a contribution to CallHarbor.

## Reporting problems

- Security vulnerabilities: do not open a public issue. Follow [`.github/SECURITY.md`](.github/SECURITY.md).
- Bugs, documentation problems and enhancement requests: open a GitHub issue at https://github.com/CallHarborMCP/callharbor/issues. Describe what you expected, what happened, and how to reproduce it. Use synthetic data only; never include real credentials, call audio, transcripts or personal data.

## Proposing changes

1. Open an issue first for anything larger than a documentation fix, so the change can be checked against the product contract.
2. Work on a branch and open a pull request against `main`.
3. Keep each pull request focused on one change and explain why it is needed.
4. Pull requests must pass the required CI check (`required`) and receive independent review before merge. Direct commits to `main` are blocked by the repository ruleset. How review is recorded is described in [GOVERNANCE.md](GOVERNANCE.md).

The canonical product, architecture, security and API contracts are in `.agents/`. GitHub issues define planned changes and their acceptance criteria. An explicit owner-authorized issue changing a locked contract authorizes the corresponding contract and lock-manifest updates in the reviewed PR; no separate release specification is needed. Release publication requirements are in `.agents/RELEASE_QUALITY.md`.

## Acceptable contributions

- Changes that follow the contracts in `.agents/` and the guidance in `AGENTS.md`.
- Documentation that is accurate for the current state of the repository. Do not describe planned behaviour as implemented.
- Tests for any new behaviour. Application code must come with tests at the level set in `.agents/TEST_STRATEGY.md`.
- No custom cryptography, no committed secrets, and no tests that make paid calls or incur hosted AI charges.

## Development setup

Tool versions are pinned in `.mise.toml`, and the exact versions and checksums are locked in `mise.lock`. Use mise 2026.12.19 or newer: that is the minimum, the first version with `mise lock --check`. CI pins its own version in the `version:` input of the workflows. `.mise.toml` sets `min_version` to 2026.12.19 as a soft floor, so an older mise prints a warning on every call and `mise exec` still works. Older versions cannot read the lockfile (lockfile version 5), so `mise install --locked` exits non-zero on them; upgrade with `mise self-update`. After changing a tool in `.mise.toml`, run `mise lock` and commit `mise.lock` with it; `mise lock --check` (run by the lint stage when the local mise has it, from 2026.12.19 on) fails when they disagree.

```sh
mise install
mise exec -- bash scripts/verify-local.sh --quick
```

Run the full command without `--quick` only when you need the production Docker and browser end-to-end checks.

`web/` runs TypeScript 7 (the `typescript7` alias) for `typecheck` and `build`. The `typescript` name is aliased to `@typescript/typescript6` only because typescript-eslint needs the TypeScript compiler API, which TypeScript 7 does not ship. Remove this side-by-side setup once typescript-eslint supports the TypeScript 7 API.

## Code style

- Go code follows the Effective Go and Go Code Review Comments conventions. It must be formatted with `gofmt` and pass `go vet`, `golangci-lint`, `gosec` and `go test -race`. `govulncheck` runs in `mise run audit`.
- TypeScript and React code follows the typescript-eslint `strict` and `stylistic` shared configs and the `eslint-plugin-security` recommended rules. `npm run lint` must pass with zero warnings, and `tsc` runs in strict mode (`web/tsconfig.app.json`). The enforced tooling is described in `.agents/CODE_QUALITY.md`.
- Secrets must never be committed. `scripts/verify-local.sh` runs `gitleaks git --log-opts=HEAD` (the history reachable from `HEAD`) and `gitleaks dir` (the working tree).

## Testing policy

- New functionality must include automated tests at the level described in `.agents/TEST_STRATEGY.md`.
- Bug fixes must include behavioral regression coverage of the reported failure and its boundary, judged against the acceptance criteria and expected behavior; an existing suitable test may serve.
- Go statement coverage must be at least 80%, measured with `go test -coverprofile` and enforced by `scripts/verify-local.sh` and the `required` check. React statement coverage is enforced at 80% by Vitest V8 in `web/vite.config.ts` and runs in `verify-local.sh`. React branch coverage is printed by `verify-local.sh` but is not gated.
- Tests must not be weakened, skipped or removed to make a change pass.
- Only test files may be excluded from coverage (the React configuration excludes `src/**/*.test.{ts,tsx}` and nothing else). Any other exclusion needs a written reason in the pull request.
- `scripts/verify-local.sh` runs the static analysis, formatting checks, workflow analysis, secret scanning and tests above. The `required` workflow runs the same script on every pull request and blocks merge when it fails. Dependency vulnerability audits (`govulncheck`, `npm audit`) run in `scripts/audit-dependencies.sh` (`mise run audit`), in the scheduled `vulnerabilities.yml` workflow and before a release is first published, not on each pull request. The `dependency-review` job in `required.yml` checks newly introduced dependencies on pull requests.
- Formatting: `mise run fmt` rewrites web TypeScript, JavaScript, `.mjs` and CSS with prettier, and shell scripts with shfmt. The lint stage only checks. Files listed in `web/.prettierignore` or marked `ignore = true` in `.editorconfig` predate the formatter and are formatted only when they are changed in a reviewed commit.
- Pull requests use `.github/pull_request_template.md`. Report security vulnerabilities through private reporting (`.github/SECURITY.md`), never in an issue or pull request. In full mode, each stage (`lint`, `go-test`, `web`, `compose-e2e`, `browser-e2e`, `candidate`) runs as its own `verify` job; run one locally with `bash scripts/verify-local.sh --full --stage <name>`.

## Sign-off (Developer Certificate of Origin)

By contributing, you certify that you wrote the change or have the right to submit it under the Apache License 2.0, in line with the [Developer Certificate of Origin 1.1](https://developercertificate.org/). Sign each commit with `git commit -s`, which adds a `Signed-off-by:` line.

## Code of conduct

All participants must follow the [Code of Conduct](CODE_OF_CONDUCT.md).

## Governance

Decisions about the project are made as described in [GOVERNANCE.md](GOVERNANCE.md).

## License

CallHarbor is licensed under the Apache License, Version 2.0. See [LICENSE](LICENSE).
