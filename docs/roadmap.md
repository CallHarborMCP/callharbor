# Qualification status and roadmap

This page is a public index of current evidence and known limits, not a release plan. Work planning and scope live only in the [GitHub issue tracker](https://github.com/CallHarborMCP/callharbor/issues). Use the issues for current status; do not infer completion from a capability being described here.

## Direction

Over the next year the project intends to deliver and maintain the product scope described in the README and `.agents/PRODUCT_SCOPE.md`, and to harden its security and quality evidence. Each concrete planned change is tracked only as a public [GitHub issue](https://github.com/CallHarborMCP/callharbor/issues); this page does not list dates or versions. The [non-goals](#non-goals--not-implemented) below state what the project will not do.

## Current evidence and boundaries

- **Deployment:** the repository includes a Docker Compose guide for one nonroot application image and one persistent data volume, plus an external TLS reverse proxy. The primary install is a published stable `vX.Y.Z` release; source build is the alternative for development and unreleased revisions. Releases are produced by the release workflow as GHCR multi-architecture images with GitHub artifact attestations; see [Docker deployment](operations/docker.md) and [`.agents/RELEASE_QUALITY.md`](../.agents/RELEASE_QUALITY.md).
- **Automated call behavior:** production-container E2E tests exercise simulated Telnyx, Realtime and GPT-Live endpoints, both explicit voice protocols, MCP and recovery. They prove behavior against independent fakes, not live service compatibility or call quality. See [Compose E2E](development/compose-e2e.md).
- **Telnyx:** no live Telnyx call has been made. Real callback/media behavior, timing, call status, hangup and billing remain unverified. Autonomous qualification runs against independent emulators; a live Telnyx call is optional external validation, not a release prerequisite. See [calls and Telnyx setup](operations/calls-telnyx.md#what-is-not-yet-verified) and [protocol evidence](protocol/FEASIBILITY.md).
- **Voice providers:** provider sessions have been tested against independent emulators. Arbitrary gateways and model aliases require a successful protocol-specific handshake and supported capabilities; profile validation is not a paid/live call test. Real subscription endpoint support and charges are unverified. Operators may incur normal Telnyx carrier charges and charges for their subscription-backed voice endpoint; these are not separately billed AI APIs.
- **Transcripts and recordings:** recordings are local and opt-in. Voice transcript fidelity has documented per-protocol provenance/limitations; audible-only agent words after interruption cannot always be reconstructed. See [retention](operations/retention.md), [recording encryption](security/recording-encryption.md), and [protocol evidence](protocol/FEASIBILITY.md#4-transcript-fidelity-findings-and-v1-decisions).
- **ChatGPT/MCP:** built-in OAuth/MCP is exercised with local clients and test fixtures, but a real connection through the ChatGPT hosted user interface is not verified. See [OAuth/MCP verification status](operations/oauth-mcp.md#verification-status). OpenAI's [connector deployment guidance](https://developers.openai.com/plugins/deploy/connect-chatgpt) is external setup guidance, not evidence that CallHarbor has been verified in that UI.
- **OIDC:** end-to-end coverage uses an independent simulator; no production identity provider has been verified. See [OIDC status](operations/oidc.md#status-and-test-scope).
- **Security and recovery:** design and deployment controls are summarized in the [security overview](security/overview.md); the [restore guide](operations/backup-restore.md) describes keyed restore and recovery drills.

## Tracked qualification work

Check the authoritative GitHub issues for qualification and readiness work, including [#78](https://github.com/CallHarborMCP/callharbor/issues/78) (verify integrated product quality and close remaining qualification gaps) and [#90](https://github.com/CallHarborMCP/callharbor/issues/90) (readiness). Live provider and telephony calls are optional external validation and are not a prerequisite for those issues. This list is a set of links, not a substitute status board or release specification.

## Non-goals / not implemented

The current product does not provide an AI-provider WebRTC or SIP transport, an inbound receptionist, campaigns/bulk dialing, live human takeover, country-specific recording announcements, Telnyx AI/STT/TTS/AMD/cloud recording, or a separately billed AI API or secondary service, whether mandatory, optional or fallback. Do not treat future interface possibilities or issue proposals as shipped functionality.
