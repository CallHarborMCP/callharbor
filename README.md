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

The primary path installs a published release: stable `vX.Y.Z` GitHub Release assets and a digest-pinned image. It needs no Git checkout, Go or Node. Building from source is the alternative for development and unreleased revisions.

**Requirements:** a trusted Linux host with local rootful Docker Engine 28+, the Compose plugin, Bash, curl, OpenSSL and `sudo`. The release install also needs `sha256sum` and [GitHub CLI](https://cli.github.com/) (`gh`) for attestation checks. The source build also needs Git. Calls and remote MCP also need a public HTTPS hostname and a separately operated reverse proxy. The service binds to loopback; do not expose port 8080 directly.

**Published-release quickstart** (for a new installation only):

1. Choose a stable `vX.Y.Z` release from the [GitHub Releases](https://github.com/CallHarborMCP/callharbor/releases) page. Do not invent a version. [`/releases/latest`](https://github.com/CallHarborMCP/callharbor/releases/latest) opens the most recent one.

2. Run the guarded **download-and-verify** block, then the guarded **clean-install (published release)** block, from the [Docker guide](docs/operations/docker.md#clean-install-published-release). In the first block, set `REL` to your chosen version and change nothing else. The first block downloads the release's `compose.yaml`, `example.env`, `INSTALL.txt` and `SHA256SUMS`, verifies their attestations and checksums and the image attestation for the digest pinned in `example.env`, and copies `compose.yaml` and `example.env` into `~/callharbor` only if all checks pass. Then run the second block from `~/callharbor`. It refuses to run over an existing installation, creates the master key, the backup directory and `.env`, and starts Compose.

3. Check the service on the host:

   ```sh
   curl -fsS http://127.0.0.1:8080/healthz
   curl -fsS http://127.0.0.1:8080/readyz
   ```

4. Complete first-admin setup before opening anything to the internet. From your workstation, open a tunnel, then browse to the instance:

   ```sh
   ssh -L 8080:127.0.0.1:8080 operator@host
   ```

   Open `http://localhost:8080` and create the first administrator.

5. Publish the app behind a TLS reverse proxy that forwards to `http://127.0.0.1:8080` (see [Public HTTPS and WSS](docs/operations/docker.md#public-https-and-wss)). Then set `CALLHARBOR_PUBLIC_URL=https://your-hostname` in the runtime settings file, `~/.config/callharbor/runtime.env` by default, and apply it from the install directory:

   ```sh
   docker compose config --quiet && docker compose up -d
   ```

Back up the master key (`CALLHARBOR_MASTER_KEY_PATH`) separately: without it, encrypted secrets and recordings are unrecoverable. See [secrets](docs/operations/secrets.md) and [backup and restore](docs/operations/backup-restore.md).

**Alternative: build from source** (for development and unreleased revisions, new installation only). Clone the repository and check out the revision you intend to deploy, then run the guarded **clean-install (source build)** block from the [Docker guide](docs/operations/docker.md#clean-install-source-build), verbatim. It refuses to run over an existing installation, builds the image locally, creates `.env`, the master key and the backup directory, and starts Compose. Then continue with the health checks, first-admin setup and reverse-proxy steps above.

```sh
git clone https://github.com/CallHarborMCP/callharbor.git
cd callharbor
```

## Status and limitations

- **Releases are stable only.** Releases are published as stable `vX.Y.Z` GitHub Releases with images in `ghcr.io/callharbormcp/callharbor` for `linux/amd64` and `linux/arm64`. Pin the digest from the release's `example.env`; do not rely on the `latest` tag.
- **Tests use simulators.** Automated tests run against independent Telnyx and voice-provider simulators and make no paid calls.
- **Not verified:** real Telnyx and voice-provider compatibility, call quality, and a hosted ChatGPT connection.
- **Calls need** your own Telnyx account and a compatible voice WebSocket endpoint, explicitly selected as Realtime or GPT-Live. Telnyx carrier and subscription charges still apply. There is no separately billed AI API.
- **Calls are started** through an MCP client (`make_call`) or the REST API (`POST /api/v1/calls`). The web app has no call-placement form.
- **Not implemented:** inbound receptionist, campaigns, human takeover, and AI-provider WebRTC or SIP transport.

Full details: [limitations and qualification status](docs/roadmap.md#current-evidence-and-boundaries) and [non-goals](docs/roadmap.md#non-goals--not-implemented).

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
