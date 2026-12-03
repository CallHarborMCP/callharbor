# CallHarbor

**Self-hosted, lightweight, multi-user AI calling platform.**

<p align="center">
  <a href="https://github.com/CallHarborMCP/callharbor/actions/workflows/required.yml"><img alt="Required CI status" src="https://img.shields.io/github/actions/workflow/status/CallHarborMCP/callharbor/required.yml?branch=main&label=required"></a>
  <a href="https://scorecard.dev/viewer/?uri=github.com/CallHarborMCP/callharbor"><img alt="OpenSSF Scorecard score" src="https://api.scorecard.dev/projects/github.com/CallHarborMCP/callharbor/badge"></a>
  <a href="LICENSE"><img alt="Apache-2.0 license" src="https://img.shields.io/github/license/CallHarborMCP/callharbor"></a>
</p>

CallHarbor is an autonomous outbound-calling product with a responsive React web UI, an OAuth-protected MCP server, Telnyx telephony and configurable Realtime and GPT-Live voice gateways. It stores call timelines, transcripts and optionally locally recorded audio with configurable retention.

> Development status: application foundations are implemented, but end-to-end calling and release qualification are not yet complete. See the GitHub issues for remaining work.

## Development

**Browser end-to-end tests** (`web/tests-e2e`) run against the production binary and a real SQLite data directory. `calls.spec.ts` seeds synthetic call history with `go run ./scripts/e2eseed --data-dir <dir> --token <token> --owner <username>`. The seeder is test-only: it writes fake calls, recipients and costs through the production storage, secret and call-state code, never calls a provider, and refuses a database that has not been migrated by the server. Run `bash scripts/build-web.sh` before Playwright so the embedded web assets match the current source.

The Compose end-to-end suite, which runs the production image against simulated carrier and voice endpoints, is described in `docs/development/compose-e2e.md`. The browser suite, its visual regression projects and the baseline update process are described in `docs/development/browser-e2e.md`.

Screenshots of the web UI, taken from the production build with synthetic data:

![Dashboard on desktop, light theme](docs/assets/screenshots/dashboard-desktop.png)

*Dashboard at 1440 px, light theme, All time window. Calls are synthetic.*

![Call detail on desktop with a recording and transcript](docs/assets/screenshots/call-detail-desktop.png)

*A recorded appointment call at 1440 px, with its transcript and outcome. The call and the audio are synthetic.*

![Call history on a phone](docs/assets/screenshots/call-history-phone.png)

*The calls list at 390 px. Recipients and numbers are synthetic.*

![Appearance settings on desktop](docs/assets/screenshots/appearance-settings-desktop.png)

*The appearance settings at 1440 px. Choices are saved to the account, not to the browser.*

![Dashboard on a phone in the dark theme](docs/assets/screenshots/dashboard-phone-dark.png)

*Dashboard at 390 px in the dark theme.*

Developer tool versions are pinned in `.mise.toml`. Install [mise](https://mise.jdx.dev/) once if it is missing (`curl -fsSL https://mise.run | sh`; binary defaults to `~/.local/bin/mise`), then use `mise install` and `mise exec -- bash scripts/verify-local.sh --quick` for quick tests. Use `mise exec -- bash scripts/verify-local.sh` for full production Docker/browser E2E (also used by GitHub CI). In GitHub Actions, the official `jdx/mise-action` supplies the same Go and Node versions. Go modules and npm manage project dependencies; do not install a custom toolchain manager.

Dependency updates use [Renovate](https://github.com/apps/renovate). `renovate.json` monitors Go modules, npm, `.mise.toml`, Docker and GitHub Actions without custom managers or scripts. The GitHub organization owner must grant the Renovate GitHub App access to this repository (or choose all repositories). Renovate proposes PRs; developers/agents review and merge them after required CI.

- Docker deployment (single image, volume, health endpoints): `docs/operations/docker.md`
- Secrets and the master key (generation, file permissions, backup, loss, rotation): `docs/operations/secrets.md`
- Retention of recordings, transcripts and audit events (settings, deletion rules): `docs/operations/retention.md`
- Backup, restore, upgrades and rollback: `docs/operations/backup-restore.md`
- Remote MCP authorization (built-in OAuth 2.1, `CALLHARBOR_PUBLIC_URL`, verification status): `docs/operations/oauth-mcp.md`
- Optional OpenID Connect sign-in (provider file, redirect URI, linking, logout limits, simulator-only test scope): `docs/operations/oidc.md`
- Outbound calls, Telnyx setup, call limits, cost semantics and live-unverified behavior: `docs/operations/calls-telnyx.md`
- Canonical product contract: `.agents/PRODUCT_SCOPE.md`
- System design: `.agents/ARCHITECTURE.md`
- Security: `.agents/SECURITY.md`
- API contract: `.agents/API_CONTRACT.md`
- UI/UX contract: `.agents/UX.md`
- Test strategy: `.agents/TEST_STRATEGY.md`
- Release gate: `.agents/DEFINITION_OF_DONE.md`
- Planned changes and release scope: [GitHub issues](https://github.com/CallHarborMCP/callharbor/issues)
- Engineering instructions: `AGENTS.md` (tool-independent).

Public documentation and genuine application screenshots are maintained alongside the implementation. Engineering and release-quality standards live in `.agents/DOCUMENTATION.md` and `.agents/DEFINITION_OF_DONE.md`.

Deployment design: single production Docker image, one persistent volume, no Redis/PostgreSQL/LiveKit/OpenClaw, Docker Compose instructions and GHCR release. External dependency: user-provided Telnyx account and an OpenAI-compatible realtime gateway.

## Required voice architecture

The voice architecture supports two independently selectable protocol families: OpenAI-compatible Realtime WebSocket and GPT-Live primary WebSocket. Both use the Telnyx outbound media bridge behind transport-independent call/audio boundaries. WebRTC and SIP remain future options; never claim unverified provider/model compatibility.
