# CallHarbor

**Self-hosted, multi-user outbound AI calling with a web interface and remote MCP.**

<p align="center">
  <a href="https://github.com/CallHarborMCP/callharbor/actions/workflows/required.yml"><img alt="Required CI status" src="https://img.shields.io/github/actions/workflow/status/CallHarborMCP/callharbor/required.yml?branch=main&label=required"></a>
  <a href="https://scorecard.dev/viewer/?uri=github.com/CallHarborMCP/callharbor"><img alt="OpenSSF Scorecard score" src="https://api.scorecard.dev/projects/github.com/CallHarborMCP/callharbor/badge"></a>
  <a href="LICENSE"><img alt="Apache-2.0 license" src="https://img.shields.io/github/license/CallHarborMCP/callharbor"></a>
</p>

CallHarbor is a self-hosted application for preparing and managing autonomous outbound calls. Its web app provides user and administrator workflows; its OAuth-protected MCP endpoint lets a user-authorized client read call information and request calls. Calls use Telnyx Call Control and media streaming, paired with one of two explicitly selected voice WebSocket protocols. Call timelines and transcripts are retained locally; local audio recording is optional and disabled by default.

> **Status and limits:** No release has been published yet, so there is no release image or versioned release artifact to install. Until the first release, use the source-build Compose install below. Published releases will be GHCR multi-architecture (amd64 and arm64) images with GitHub artifact attestations; see [published releases](docs/operations/docker.md#published-releases). Automated end-to-end coverage uses independent simulators, not live Telnyx or paid AI services. Real Telnyx and voice-provider compatibility, real-world call quality and hosted ChatGPT UI connection have not been verified. Live provider and telephony calls are optional external validation, not a release prerequisite. See [limitations and qualification tracking](docs/roadmap.md#current-evidence-and-boundaries).

## Install with Docker Compose

The [published-release install](docs/operations/docker.md#clean-install-published-release) needs no Git checkout, Go or Node: download a release's four assets, verify them with `sha256sum` and `gh attestation verify`, then run the guarded install, which lets Compose pull the digest-pinned image. No release is published yet, so until the first `vX.Y.Z` release, use the source build below. Do not substitute a mutable tag such as `latest`.

Requirements: a trusted Linux host with local rootful Docker Engine 28+, the Compose plugin, Bash, OpenSSL, curl, `sha256sum`, [GitHub CLI](https://cli.github.com/) (`gh`, for attestation checks) and `sudo`; source builds also need Git. Calls and remote MCP also need a public HTTPS hostname with a separately operated reverse proxy. Keep the application bound to loopback; do not expose port 8080 directly. Before public ingress, finish first-admin setup over loopback or an SSH tunnel. This is for a **new install with no existing `.env` or CallHarbor data volume**; do not overwrite an existing deployment's configuration. The authoritative [Docker deployment guide](docs/operations/docker.md) contains guarded master-key creation, backup-directory setup, reverse-proxy requirements, recovery procedures and troubleshooting.

Source build (interim, until a release is published): use the [Docker deployment guide's clean-install source-build procedure](docs/operations/docker.md#clean-install-source-build) verbatim. It copies `example.env` without overwriting an existing `.env`, sets the exact `callharbor:src-$(git rev-parse HEAD)` tag, builds that image explicitly, creates/protects the master key and backup directory, and starts Compose. Do not start the service until those steps have populated the required image, key and backup-path settings. Keep `CALLHARBOR_PUBLIC_URL` absent from the application runtime environment until the first-admin wizard is complete; then activate the exact public origin through the runtime env file as described in the guide.

Complete first-admin setup through loopback or an SSH local port forward before enabling public ingress. The Docker guide documents the one nonroot image, one persistent data volume, trusted proxy configuration, callback/WSS ingress, configuration and current image availability. For key custody, see [secrets](docs/operations/secrets.md); for backup/restore and upgrades, see [backup/restore](docs/operations/backup-restore.md).

## Product screenshots

These are actual Playwright captures from the running production build using synthetic showcase data. Phone numbers are reserved examples; the audio is generated fixture audio, not a real call.

![CallHarbor dashboard at desktop width, light theme](docs/assets/screenshots/dashboard-desktop.png)

*Dashboard, 1440 px, light theme.*

![Call detail with transcript, timeline, outcome and playable fixture recording](docs/assets/screenshots/call-detail-desktop.png)

*Call detail, 1440 px. The call, transcript, timeline and playable WAV are synthetic fixtures.*

![Call history on a phone-sized viewport](docs/assets/screenshots/call-history-phone.png)

*Call history, 390 px. Names and reserved numbers are synthetic.*

![Appearance preferences at desktop width](docs/assets/screenshots/appearance-settings-desktop.png)

*Appearance settings, 1440 px. The demo account has opted into recording and uses extended retention; these are not installation defaults.*

![Dashboard on a phone-sized viewport in dark theme](docs/assets/screenshots/dashboard-phone-dark.png)

*Dashboard, 390 px, dark theme.*

## What it does

- Separate user and administrator accounts with server-enforced ownership boundaries; optional OIDC sign-in can be configured.
- Telnyx Call Control, signed webhooks and bidirectional media streaming. This is not a SIP PBX.
- Two independent, explicitly selected AI voice profiles: `realtime_ws` (OpenAI-compatible Realtime event protocol) and `live_ws` (GPT-Live primary WebSocket event protocol). Selection is not inferred from a model name. Endpoints, model IDs and aliases are configurable, but a name or text API compatibility does not prove audio compatibility: validate the actual handshake and required capabilities. CallHarbor rejects protocol/capability mismatch rather than silently switching.
- Local call history, event timeline, outcome, transcript and authorized recording playback/download; configurable retention and access auditing.
- Built-in OAuth 2.1 authorization for remote MCP clients, with PKCE, consent, scoped tokens and revocation. A hosted ChatGPT connection is not verified; see [MCP setup and verification status](docs/operations/oauth-mcp.md).

Calls need a configured Telnyx account and compatible voice WebSocket endpoint. Telnyx is used for telephony, not its optional AI, STT, TTS, AMD or cloud-recording add-ons. The supported AI configuration is one configurable voice endpoint per profile, using capability included in an existing ChatGPT subscription. CallHarbor uses no separately billed AI API and no second or secondary AI service, including as an optional or fallback mode. Normal Telnyx carrier charges and any subscription charges still apply; these are charges, not supported feature scope. Live subscription endpoint compatibility is unverified. The app does not offer WebRTC or SIP connectivity to an AI provider. The call brief is supplied at voice-session startup when the Telnyx media stream attaches; the Telnyx dial request necessarily occurs first. Human takeover, inbound receptionist, campaigns and country-specific legal notices are not implemented.

## User and administrator guides

1. An administrator completes first-run setup. In the web UI, **Administration** contains **Users**, **Policies**, **Sharing**, **Audit log**, **Diagnostics**, and **Content access**; account creation/deactivation, call policy, profile grants, security review and support access are administrator-only. See [administration](docs/operations/admin.md).
2. A user signs in, opens **AI profiles**, creates/selects an outbound voice profile with an explicit Realtime or GPT-Live protocol, then creates a Telnyx profile or uses an explicitly granted one. **Validate connection** performs a non-dialing/no-audio provider probe (but does contact configured endpoints); see [Telnyx setup](docs/operations/calls-telnyx.md), [AI profiles and capability checks](docs/operations/ai-profiles.md), and optional [OIDC](docs/operations/oidc.md).
3. To start a call, the user requests it through an authorized MCP client (`make_call`) or the authenticated session REST endpoint (`POST /api/v1/calls`); there is no call-placement form in the current web UI. The UI is used to configure profiles and review call history, details, transcripts and recordings. Calls run asynchronously and can be followed in history; a call result is not inferred from technical call completion alone. The owner can hang up an owned call through the authenticated session REST endpoint (`POST /api/v1/calls/{call_id}/hangup`) or MCP `hangup_call` tool; administrators can end calls through the session REST route. The call detail UI currently displays call information but does not provide a hang-up control. See [the API guide](docs/operations/api.md#placing-calls) and [MCP guide](docs/operations/oauth-mcp.md).
4. In **Settings → Call recording / retention**, a user can review recording preference and retention. Recording is a separate, explicit opt-in after an advisory acknowledgement. CallHarbor does not provide legal advice, insert a consent announcement, or determine jurisdictional requirements. See [recording and retention](docs/operations/retention.md).
5. For MCP, configure the external origin and connect a client to `<origin>/mcp`; the user signs in and approves OAuth consent. See [OAuth/MCP details](docs/operations/oauth-mcp.md).

## Operations, security and architecture

- [Docker Compose deployment](docs/operations/docker.md) — canonical install, reverse proxy and WebSocket guidance, current image status and troubleshooting.
- [Secrets and master key](docs/operations/secrets.md) — key custody, backup, loss and rotation.
- [Backup, restore, upgrades and rollback](docs/operations/backup-restore.md) — use a separate empty volume for restore drills; restore with the original encryption key.
- [Retention](docs/operations/retention.md) — configurable recording, transcript and audit windows.
- [Security overview](docs/security/overview.md), [threat model](docs/security/threat-model.md) and [vulnerability reporting policy](.github/SECURITY.md).
- [System architecture](docs/architecture.md), [API reference](docs/operations/api.md), [protocol feasibility evidence](docs/protocol/FEASIBILITY.md), and [roadmap / qualification status](docs/roadmap.md). Planned work is tracked in the [GitHub issue tracker](https://github.com/CallHarborMCP/callharbor/issues), not a separate release plan.

## Development and verification

Go and Node versions are pinned in `.mise.toml`. Install mise if needed, then from the repository root:

```sh
mise install
mise exec -- bash scripts/verify-local.sh --quick
```

The full `mise exec -- bash scripts/verify-local.sh` runs the production Docker and browser end-to-end gates; it uses only simulated Telnyx and voice-provider endpoints and makes no paid calls. For targeted production browser captures and the pinned visual-baseline procedure, see [browser E2E](docs/development/browser-e2e.md); Compose simulator topology and coverage are in [Compose E2E](docs/development/compose-e2e.md). The durable guide to what a candidate must pass, what each command proves and which limits remain is [product qualification](docs/development/product-qualification.md). The README screenshots are checked against the production UI and their relative links/alt text are checked by the `readme` Playwright project. Never bless changed visual baselines without inspecting the images and obtaining independent review. The screenshot fixture seeder is test-only and does not place calls. These commands do not test provider subscriptions or live call behavior.

## Project and disclosure

CallHarbor is distributed under [Apache-2.0](LICENSE). No GHCR release tags are published yet; do not assume a `latest` image exists. Once releases are published, the release workflow will publish them as GHCR multi-architecture images with GitHub attestations; the [Docker guide](docs/operations/docker.md#published-releases) explains how to choose, verify and install them. Dependency updates are proposed by Renovate and reviewed through normal PR/CI. Report security issues privately using the process in [.github/SECURITY.md](.github/SECURITY.md), not public issues. Contributions should include suitable tests and documentation and must not weaken the product/security contracts. See [AGENTS.md](AGENTS.md) for repository engineering instructions.
