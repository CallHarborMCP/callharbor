# Security contract

- Admin and user roles enforced server side at every boundary; multi-admin; per-user data/credentials/recordings. Admin cross-user reads explicitly authorized and security-audited.
- Built-in local accounts with modern password KDF (Argon2id or audited equivalent), secure password/session reset, anti-brute-force controls, secure cookies, CSRF protections. Optional external OIDC issuer allowlist, validation of id-token signature, issuer, audience, nonce, state, stable `(issuer, sub)` identity linking, no blind account takeover on email match.
- MCP OAuth 2.1 authorization server: Authorization Code + PKCE S256, discovery, protected resource metadata, scopes, client identification, appropriate registration/metadata handling, refresh-token rotation/revocation, protected redirect URI validation, consent. Use mature maintained libraries; no custom crypto. Demonstrate ChatGPT remote MCP authorization end-to-end against test client; do not claim real UI connection tested unless tested.
- At-rest encryption of user telco/AI API keys, appropriate protection of recordings, secret key supplied on persistent file or environment with safe backup/rotation instructions. Never commit secrets, tokens, call audio or PII fixtures.
- Telnyx Ed25519 signed webhook verification based on original raw body with timestamps/replay window; fail closed; dedupe events. Media WebSocket authenticate/correlate with issued session token; no anonymous stream hijack.
- SSRF-safe configurable gateway endpoint/webhook URLs: private IP allowed for self-hosted endpoints only by deliberate admin-approved policy; redirection, DNS rebinding and cross-tenant network access considered. Redact headers/logs.
- Outbound guardrails: account owner grants, E.164, allow/deny lists, configurable limits/duration/concurrency and explicit approvals if configured, rate limits, idempotency. No accidental automatic launch by UI previews or tests.
- Secure media stream and download requests, range support, short-lived access where needed. No publicly guessable recording links. Access events audited.
- Safe Docker defaults, nonroot, least privileges, no docker socket. Threat modeling and automated negative tests mandatory.

## Threat model and reporting
- The threat model is `docs/security/threat-model.md`. Vulnerability reports follow `.github/SECURITY.md`.

## Supply chain and dependencies
- GitHub Actions in `.github/workflows` are pinned by full commit SHA. Renovate keeps the pins current (`helpers:pinGitHubActionDigests`). The Docker base images in `Dockerfile` and `e2e/Dockerfile` are pinned by digest.
- Tools are pinned in `.mise.toml` and checksummed in `mise.lock`. The `lint` stage runs `mise lock --check`, which fails on drift. The shellcheck and shfmt checksums are anchored only by the GitHub asset digests recorded in `mise.lock`. The `govulncheck` entry uses the `go:` backend without a checksum block, so its module integrity relies on the Go checksum database.
- Static analysis fails `required`. The `lint` stage runs gosec, golangci-lint, zizmor, actionlint, shellcheck and gitleaks. The `web` stage runs ESLint with `eslint-plugin-security` (`--max-warnings 0`).
- CodeQL is GitHub's default setup, configured in repository settings, with no workflow file in this repository. Its findings are reported on pull requests but are not required. The `main` ruleset requires only the `required` check, so CodeQL does not block merging.
- `dependency-review` in `required.yml` runs on pull requests. It fails on newly introduced runtime-scope dependencies with an advisory of severity low or higher; the job uses the action's defaults.
- `vulnerabilities.yml` runs `scripts/audit-dependencies.sh` (govulncheck and npm audit) daily. It also scans the published image with grype (`--only-fixed --fail-on high`).
- The `validate` job of `release.yml` runs `mise run audit` before a tag is first published.
- Suppressions need a recorded reason. The `#nosec` comments (gosec), `//nolint` comments and ESLint disables in this repository carry one. Known gap: the `gitleaks:allow` markers in code have no reason text.
- Release checksums (`SHA256SUMS`) cover the release assets. GitHub build-provenance attestations cover the image and the assets. Verification steps are in `docs/operations/docker.md` and `RELEASE_QUALITY.md`.
- Controls not applied, with reasons: immutable releases are disabled by the repository owner, and GitHub secret scanning and push protection are disabled, so gitleaks in `lint` is the secret scanner. `bodyclose`, `noctx` and `contextcheck` are not enabled in `.golangci.yml`, which gives the reason.

## Least privilege, secrets and data
- Publication permissions are granted only to tag-triggered release jobs (`RELEASE_QUALITY.md`).
- The master key is read from `CALLHARBOR_MASTER_KEY_FILE` or from `CALLHARBOR_MASTER_KEY`. `compose.yaml` mounts it as a Docker secret. Provider secrets are AES-256-GCM encrypted and are never returned to HTTP callers.
- Recordings are encrypted on disk, and a WAV file exists only in memory for an authorized read (`docs/security/recording-encryption.md`).
- The final image runs as `nonroot` on distroless, and `compose.yaml` publishes the port on `127.0.0.1` only. Known gap: `compose.yaml` sets neither `read_only` nor `cap_drop`.
- Secrets, call audio, transcripts and personal data must not appear in fixtures, logs or reports. gitleaks scans the tree and the git history in `lint`.
