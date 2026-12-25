# Security overview

This page summarizes the security boundaries operators should understand before exposing a CallHarbor installation. It is not a security certification or guarantee that every deployment is safe. The repository threat model, with per-risk controls, tests and accepted residual risks, is in [threat-model.md](threat-model.md). Configure and maintain the host, TLS proxy, secrets, backups and network policy according to your threat model. Report vulnerabilities through the private process in [`.github/SECURITY.md`](../../.github/SECURITY.md); do not post exploit details publicly.

## Trust boundaries and sensitive data

- **Users and administrators:** CallHarbor has `user` and `admin` roles. Authorization is enforced server-side for REST, MCP, recordings and call resources. Users normally access only their own data. Cross-user administrator content access is explicit, reason-required and audited.
- **Credentials:** Telnyx and voice-provider credentials are write-only in profile APIs and encrypted with the installation master key. The key is supplied separately from SQLite data. Back up the key securely and separately; losing it makes encrypted secrets and recordings unrecoverable. Do not put credentials in URLs or logs.
- **Recordings/transcripts:** recordings are local, opt-in and served only through authorized routes; access is audited. Retention is configurable. Backups can retain data beyond its live expiration until those backup sets are pruned. See [retention](../operations/retention.md), [secrets](../operations/secrets.md) and [backup/restore](../operations/backup-restore.md).
- **Provider input:** recipient speech, provider responses, webhook payloads and user-configured endpoint metadata are untrusted. Telnyx webhooks are signature-checked before processing; events are deduplicated. A callee cannot change the approved call objective, authorization, limits or tool policy.

## Deployment controls

- The Compose setup, for both published releases and source builds, runs one nonroot application container, maps one persistent data volume, mounts the master key read-only and binds the service to loopback. Do not expose port 8080 directly or grant the container Docker socket/host privileges.
- Terminate public TLS at a separately operated reverse proxy. Telnyx's per-call media endpoint uses a WebSocket Secure (WSS) upgrade; the browser web/API and remote MCP endpoints use HTTPS, with MCP over Streamable HTTP (not WebSocket). Configure the exact public HTTPS origin explicitly. Trust forwarded client addresses only from the exact proxy IP/CIDR that connects to the service; never trust arbitrary client-provided forwarded headers. See [Docker](../operations/docker.md) and [OAuth/MCP proxy guidance](../operations/oauth-mcp.md#behind-a-reverse-proxy).
- Public callback and media endpoints must be reachable by Telnyx. AI gateway endpoints are user/provider-controlled destinations and are subject to address policy to reduce SSRF exposure. Private AI endpoints are blocked by default; enabling them requires an operator allowlist and deliberate admin policy. Compose `.env` supplies interpolation values and is not passed into the container. Application settings, including `CALLHARBOR_AI_PRIVATE_NETWORKS`, go in the runtime settings file that `CALLHARBOR_OPTIONAL_ENV_FILE` names. Read the [configuration reference](../operations/configuration.md) before enabling private destinations.
- OAuth remote MCP access requires the configured public HTTPS origin. A token is scoped to its user, audience and granted scopes; clients require authorization/consent and can be revoked. A successful local test is not evidence that a hosted client UI has been verified.

## Call and recording safety

Call initiation is explicit through MCP or the authenticated session REST API, and is subject to account ownership, destination policy, rate/concurrency/duration controls, idempotency and provider configuration. Validate profiles before placing calls, but note that an AI profile's `verified` status is not currently an admission gate: queued calls may later fail during media/session setup. Do not use a probe as evidence of a complete call.

Recording starts disabled by default. A user must explicitly opt in after an advisory acknowledgement and can still opt out per call. CallHarbor does not inject recording notices, implement jurisdiction-specific consent rules, or promise legal compliance. Protect recordings and master keys as sensitive data; perform restore drills with the original key on an isolated volume and keep public ingress disabled during recovery. See [recording and retention](../operations/retention.md) and [backup/restore](../operations/backup-restore.md).

## Security evidence and limitations

Automated security and E2E tests use local applications, SQLite and independent simulators. They are useful evidence for tested behavior but do not establish a formal audit, production penetration test, live provider qualification, or safe operation of a misconfigured host/proxy. Consult the [security contract](../../.agents/SECURITY.md) for engineering invariants and the [protocol feasibility evidence](../protocol/FEASIBILITY.md) for simulator-versus-live distinctions. The engineering contracts under `.agents/` are maintained project requirements, not public attestations or release status.
