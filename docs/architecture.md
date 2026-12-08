# Architecture

CallHarbor is a single-process Go modular monolith with an embedded React/TypeScript web app, SQLite database, and local recording storage. Production deployment uses one nonroot application container and one persistent data volume; no separate database, queue, cache, hosted runtime or AI planner is required. The source-built Compose topology and its current operational boundaries are documented in the [Docker guide](operations/docker.md).

## Request and call paths

- The Go service serves the web UI, authenticated REST API, optional OIDC sign-in, and (when `CALLHARBOR_PUBLIC_URL` is configured) the OAuth 2.1 authorization server and Streamable HTTP MCP endpoint.
- Browser and MCP requests enter a shared service layer. Identity and role/resource checks are enforced at the server boundary; SQLite is the durable source for users, profiles, calls, events, transcripts, grants, audit events and OAuth state.
- A call is an immutable validated brief queued for an asynchronous worker. The worker uses a Telnyx Call Control adapter for outbound calls, signed callbacks and bidirectional media. Telnyx is not used for transcription, speech synthesis, answering-machine detection or cloud recording.
- The media bridge connects the phone stream to exactly one explicitly chosen voice adapter. `realtime_ws` implements the OpenAI-compatible Realtime event protocol; `live_ws` implements the distinct GPT-Live primary WebSocket event protocol. Their URL shapes, startup handshakes, event types and close semantics are not interchangeable. The profile's protocol is explicit; it is not inferred from a model alias, endpoint hostname or provider label.
- Both current voice adapters use primary server-to-server WebSockets. The application validates configured handshakes and capability requirements and does not silently fall back to another protocol or paid service. The supported configuration is one voice endpoint per profile, using capability included in an existing ChatGPT subscription; no separately billed AI API or secondary service is used, including as an optional or fallback mode. The code checks protocol and capability only. It does not check account entitlements, subscription status or billing, and live subscription endpoint compatibility is unverified. A successful profile probe is not a real conversation test; arbitrary models and gateway aliases are not verified by their names alone.
- Recording, when opted into by the account owner and requested for a call, is written locally. It is not a Telnyx recording service. Database and media access are authorized and audited according to their respective resource boundaries.

## Boundaries and limitations

The telephone transport, voice protocol, and voice network transport are separate concepts: current telephone integration is Telnyx Call Control/media WebSocket; current AI protocols are Realtime or GPT-Live; current AI transport is WebSocket. WebRTC and SIP are not implemented or advertised as selectable AI transports. Adding them or another carrier requires separate authorization and verification.

Tests use independent Telnyx, Realtime and GPT-Live simulators. Those tests exercise application behavior and protocol contracts but do not prove compatibility with live services, paid plan entitlements, network quality, billing, or actual call outcomes. A ChatGPT remote MCP UI connection has also not been verified. See [protocol evidence](protocol/FEASIBILITY.md), [Compose E2E limits](development/compose-e2e.md), and [roadmap/qualification status](roadmap.md).

## Development map

- `cmd/callharbor/`: production entry point.
- `internal/identity`, `internal/oauth`, `internal/api`, `internal/mcp`: account, authorization and request boundaries.
- [`internal/service`](../internal/service), [`internal/call`](../internal/call), [`internal/callpolicy`](../internal/callpolicy), [`internal/callworker`](../internal/callworker): call briefs, policy and lifecycle coordination.
- [`internal/telephony`](../internal/telephony), including its Telnyx adapter: call-control and media integration.
- [`internal/realtime`](../internal/realtime): independent Realtime and GPT-Live voice protocol adapters.
- [`internal/audio`](../internal/audio), [`internal/voicecall`](../internal/voicecall), [`internal/recording`](../internal/recording), [`internal/transcript`](../internal/transcript): media bridging, call audio and transcript handling.
- [`internal/storage`](../internal/storage), [`internal/backup`](../internal/backup), [`internal/secrets`](../internal/secrets), [`internal/datadir`](../internal/datadir): SQLite persistence, backup/restore, protected data and data-directory handling.
- `web/`: React/TypeScript application; built assets are embedded into the Go binary.
- `e2e/`: full production-container simulator tests; `web/tests-e2e/`: browser journeys and pinned visual captures.

Run pinned tooling with `mise install`, then `mise exec -- bash scripts/verify-local.sh --quick`. The full command runs Docker and browser E2E with simulators and no paid/live providers. See [browser E2E](development/browser-e2e.md), [Compose E2E](development/compose-e2e.md), and [protocol feasibility](protocol/FEASIBILITY.md) for reproduction and evidence boundaries.
