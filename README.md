# CallHarbor

**Self-hosted outbound AI phone calls, through your own Telnyx account.**

<p align="center">
  <a href="https://github.com/CallHarborMCP/callharbor/actions/workflows/required.yml"><img alt="Required CI status" src="https://img.shields.io/github/actions/workflow/status/CallHarborMCP/callharbor/required.yml?branch=main&label=required"></a>
  <a href="https://scorecard.dev/viewer/?uri=github.com/CallHarborMCP/callharbor"><img alt="OpenSSF Scorecard score" src="https://api.scorecard.dev/projects/github.com/CallHarborMCP/callharbor/badge"></a>
  <a href="LICENSE"><img alt="Apache-2.0 license" src="https://img.shields.io/github/license/CallHarborMCP/callharbor"></a>
</p>

CallHarbor runs on a server you control and places outbound phone calls for the people who use it. A user asks for a call and states its objective. CallHarbor dials the number through your Telnyx account. An AI voice, from a voice endpoint you configure, holds the conversation. When the call ends, its outcome, transcript and any recording you chose to keep appear in the web app.

It is a self-hosted, multi-user product. You run it on a Linux server with a public HTTPS address, and you manage its users.

## Features

- **Outbound calls through Telnyx.** Calls go out over your own Telnyx account, number and connection. CallHarbor does not act as a phone system (PBX).
- **Two voice endpoint types.** Each AI profile names the endpoint type it uses, `realtime_ws` or `live_ws`. CallHarbor never guesses the type from a model name.
- **Call history.** Each call has its timeline, outcome, transcript and, if recorded, a playable recording. A user sees their own calls.
- **Recording is opt-in.** It is off by default, and each user chooses a retention period. CallHarbor adds no recording announcement and does not promise legal compliance. You are responsible for any notice or consent that your situation requires.
- **Multiple users.** Administrators manage accounts and can share an AI profile or Telnyx profile with a user, so that user can place calls with it. Optional OIDC sign-in is available.
- **Administrator access to content.** An administrator can read another user's call content, including recording audio, only by giving a reason for each read. Each read is recorded in the audit log. Plan for this if your users' privacy matters to you.
- **Calls start from a client.** An MCP client, such as an AI assistant that supports remote servers, or the REST API requests a call. The web app has no call form. It is where you set up profiles and review calls.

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

**Before you start.** You need a Linux host (amd64 or arm64) with Docker Engine 28 or newer and the Compose plugin, usable without `sudo`; `gh` (GitHub CLI), logged in; and `curl`, `sha256sum`, OpenSSL and `sudo`. Calls also need a Telnyx account with an outbound number, a compatible voice endpoint, and a public HTTPS hostname behind a reverse proxy you run. Do not expose port 8080 directly to the internet. The [Docker guide](docs/operations/docker.md#clean-install-published-release) lists the checks.

**Quickstart** (new installation):

1. Choose the newest stable release on the [Releases page](https://github.com/CallHarborMCP/callharbor/releases/latest), and set `REL` to its version (for example `vX.Y.Z`) in the first block of the guide.
2. Run the **download and verify** block from the [Docker guide](docs/operations/docker.md#1-download-and-verify). It checks the release's attestations, checksums and image digest, and copies the install files into `~/callharbor`.
3. From `~/callharbor`, run the **install and start** block from the [guide](docs/operations/docker.md#2-install-and-start). It creates the master key and `.env`, and starts the service on `127.0.0.1:8080`.
4. Check that the service is ready: `curl -fsS http://127.0.0.1:8080/readyz` prints `{"status":"ready"}`. `8080` is the default port; use your `CALLHARBOR_HOST_PORT` if you changed it.
5. Create the first administrator. Open `http://127.0.0.1:8080` in a browser on the host, or open an SSH tunnel from your workstation and use `http://localhost:8080`. Use your `CALLHARBOR_HOST_PORT` if you changed it from the default `8080`. Then sign in with the account you created. See [first administrator and sign-in](docs/operations/docker.md#first-administrator-and-sign-in).
6. Back up the master key off the host. See [back up the master key](docs/operations/docker.md#back-up-the-master-key).
7. Before you accept public traffic, set up the reverse proxy and `CALLHARBOR_PUBLIC_URL`. See [public HTTPS and WSS](docs/operations/docker.md#public-https-and-wss).
8. Next, connect Telnyx and an AI voice profile, and place your first call. See [next steps](docs/operations/docker.md#next-steps).

Building from source is the alternative for development and unreleased revisions, for a new installation only. Clone the repository, check out the revision you intend to deploy, and run the source-build block from that checkout. See the [source-build install](docs/operations/docker.md#clean-install-source-build).

```sh
git clone https://github.com/CallHarborMCP/callharbor.git
cd callharbor
```

## Status and limitations

- **Not verified against live services:** no live Telnyx or voice-provider call has been made. Automated tests use simulators and make no paid calls. Real call quality, Telnyx compatibility and a hosted ChatGPT connection are unverified.
- **Costs:** calls need your own Telnyx account, and Telnyx carrier charges apply. CallHarbor uses no separately billed AI API or secondary service. Your voice endpoint or subscription may have its own charges.
- **Not implemented:** inbound receptionist, campaigns, live human takeover, and AI-provider WebRTC or SIP transport.
- **Images:** Linux `amd64` and `arm64`. Releases are stable `vX.Y.Z` only; pin the digest from the release's `example.env`.

Details: [limitations and qualification status](docs/roadmap.md#current-evidence-and-boundaries) and [non-goals](docs/roadmap.md#non-goals--not-implemented).

## Documentation

- **Deploy and operate:** [Docker deployment](docs/operations/docker.md), [secrets and master key](docs/operations/secrets.md), [backup, restore and upgrades](docs/operations/backup-restore.md), [retention](docs/operations/retention.md), [admin guide](docs/operations/admin.md).
- **Configure:** [configuration reference](docs/operations/configuration.md), [Telnyx setup and calls](docs/operations/calls-telnyx.md), [AI profiles](docs/operations/ai-profiles.md) (including [ChatGPT sign-in](docs/operations/ai-profiles.md#chatgpt-account-sign-in-with-chatgpt) and its [manual verification](docs/operations/chatgpt-manual-verification.md)), [OIDC sign-in](docs/operations/oidc.md), [remote MCP (OAuth)](docs/operations/oauth-mcp.md).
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
