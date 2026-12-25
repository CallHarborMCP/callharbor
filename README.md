# CallHarbor

**Self-hosted, multi-user outbound AI calling with a web interface and remote MCP.**

<p align="center">
  <a href="https://github.com/CallHarborMCP/callharbor/actions/workflows/required.yml"><img alt="Required CI status" src="https://img.shields.io/github/actions/workflow/status/CallHarborMCP/callharbor/required.yml?branch=main&label=required"></a>
  <a href="https://scorecard.dev/viewer/?uri=github.com/CallHarborMCP/callharbor"><img alt="OpenSSF Scorecard score" src="https://api.scorecard.dev/projects/github.com/CallHarborMCP/callharbor/badge"></a>
  <a href="LICENSE"><img alt="Apache-2.0 license" src="https://img.shields.io/github/license/CallHarborMCP/callharbor"></a>
</p>

CallHarbor runs on your own infrastructure and places autonomous outbound phone calls through your Telnyx account. Users prepare call profiles and review call history, transcripts and recordings in the web app. An authorized MCP client, or the REST API, requests the calls.

## Features

- **Telnyx Call Control** with signed webhooks and bidirectional media streaming (not a SIP PBX).
- **Explicit voice protocols** per profile: `realtime_ws` (OpenAI-compatible Realtime events) or `live_ws` (GPT-Live events). The protocol is never inferred from a model name, and mismatches are rejected.
- **Call history** with timeline, outcome, transcript and authorized recording playback.
- **Opt-in recording** (off by default, with an advisory acknowledgement) and configurable retention. CallHarbor gives no legal advice and adds no consent announcement.
- **Multi-user accounts** with server-enforced ownership, administrator tools, and optional OIDC sign-in.
- **Remote MCP** with built-in OAuth 2.1 (PKCE, consent, scoped tokens, revocation).

## Screenshots

![CallHarbor dashboard at desktop width, light theme](docs/assets/screenshots/dashboard-desktop.png)

| Call detail, 1440 px | Appearance settings, 1440 px |
| --- | --- |
| ![Call detail with transcript, timeline, outcome and playable fixture recording](docs/assets/screenshots/call-detail-desktop.png) | ![Appearance preferences at desktop width](docs/assets/screenshots/appearance-settings-desktop.png) |

| Call history, 390 px | Dashboard, 390 px, dark theme |
| --- | --- |
| ![Call history on a phone-sized viewport](docs/assets/screenshots/call-history-phone.png) | ![Dashboard on a phone-sized viewport in dark theme](docs/assets/screenshots/dashboard-phone-dark.png) |

These are Playwright captures of the production build with synthetic showcase data: reserved example phone numbers and generated fixture audio, not a real call.

## Install with Docker Compose

CallHarbor installs from a published release: stable `vX.Y.Z` GitHub Release assets and a digest-pinned image. You do not need the source code, Go or Node. The [Docker guide](docs/operations/docker.md#clean-install-published-release) has the full commands, prerequisites and failure handling.

**Quickstart** (new installation):

1. Pick the newest stable release on the [Releases page](https://github.com/CallHarborMCP/callharbor/releases/latest). Set `REL` in the first block to its version, for example `vX.Y.Z`.
2. Check the prerequisites in the [Docker guide](docs/operations/docker.md#clean-install-published-release): Docker 28+ usable without `sudo`, and `gh` logged in for attestation checks.
3. Run the **download and verify** block from the guide. It stages the release, checks its attestations, checksums and image digest, and copies `compose.yaml` and `example.env` into `~/callharbor`.
4. From `~/callharbor`, run the **install and start** block from the guide. It creates the master key, the backup directory and `.env`, then starts the service on `127.0.0.1:8080`.
5. Check the service: `curl -fsS http://127.0.0.1:8080/readyz` returns `{"status":"ready"}`.
6. Create the first administrator through an SSH tunnel, then sign in. Follow [first administrator setup](docs/operations/docker.md#first-administrator-and-sign-in).
7. Back up the master key before you rely on the installation. See [secrets](docs/operations/secrets.md).
8. Before public access, put a TLS reverse proxy in front of the service and set `CALLHARBOR_PUBLIC_URL`. See [public HTTPS and WSS](docs/operations/docker.md#public-https-and-wss).

Building from source is the alternative for development and unreleased revisions. See the [source-build install](docs/operations/docker.md#clean-install-source-build).

Calls and remote MCP need a public HTTPS hostname and a separately operated reverse proxy. Keep port 8080 closed to the internet; the service listens on loopback only.

## Status and limitations

- **Not verified against live services:** no live Telnyx or voice-provider call has been made. Automated tests use simulators and make no paid calls. Real call quality, Telnyx compatibility and a hosted ChatGPT connection are unverified.
- **Costs:** calls need your own Telnyx account. Telnyx carrier charges apply. Voice endpoints are your own, selected as Realtime or GPT-Live.
- **Recording:** recording is opt-in and off by default. CallHarbor gives no legal advice and adds no consent announcement. You are responsible for notice and consent.
- **Calls are started** through an MCP client (`make_call`) or the REST API. The web app has no call form.
- **Not implemented:** inbound receptionist, campaigns, live human takeover, and AI-provider WebRTC or SIP transport.
- **Images:** Linux `amd64` and `arm64`. Releases are stable `vX.Y.Z` only; pin the digest from the release's `example.env`.

Details: [limitations and qualification status](docs/roadmap.md#current-evidence-and-boundaries) and [non-goals](docs/roadmap.md#non-goals--not-implemented).

## Documentation

- **Deploy and operate:** [Docker deployment](docs/operations/docker.md), [secrets and master key](docs/operations/secrets.md), [backup, restore and upgrades](docs/operations/backup-restore.md), [retention](docs/operations/retention.md), [admin guide](docs/operations/admin.md).
- **Configure:** [Telnyx setup and calls](docs/operations/calls-telnyx.md), [AI profiles](docs/operations/ai-profiles.md) (including [ChatGPT sign-in](docs/operations/ai-profiles.md#chatgpt-account-sign-in-with-chatgpt) and its [manual verification](docs/operations/chatgpt-manual-verification.md)), [OIDC sign-in](docs/operations/oidc.md), [remote MCP (OAuth)](docs/operations/oauth-mcp.md).
- **Integrate:** [API reference](docs/operations/api.md), including [placing calls](docs/operations/api.md#placing-calls).
- **Security:** [security overview](docs/security/overview.md), [threat model](docs/security/threat-model.md), [vulnerability reporting](.github/SECURITY.md).
- **Design and status:** [architecture](docs/architecture.md), [protocol feasibility](docs/protocol/FEASIBILITY.md), [roadmap and qualification status](docs/roadmap.md).

## Development

Go and Node versions are pinned in [`.mise.toml`](.mise.toml).

```sh
mise install
mise exec -- bash scripts/verify-local.sh --quick
```

The full `mise exec -- bash scripts/verify-local.sh` also runs the production Docker and browser end-to-end gates; it needs Docker. See [browser E2E](docs/development/browser-e2e.md), [Compose E2E](docs/development/compose-e2e.md) and [product qualification](docs/development/product-qualification.md).

## Contributing, security and license

- Contributions are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) first, and see [AGENTS.md](AGENTS.md) for repository engineering instructions.
- Report security vulnerabilities privately, following [.github/SECURITY.md](.github/SECURITY.md). Do not open public issues for them.
- CallHarbor is licensed under the [Apache License 2.0](LICENSE).
