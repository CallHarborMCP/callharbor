# Remote MCP reference

This page holds the protocol detail for the [remote MCP guide](oauth-mcp.md). Start there for setup. Use this page to check how the server behaves.

## Endpoints

| Endpoint | Purpose |
| --- | --- |
| `GET /.well-known/oauth-protected-resource/mcp` (also at the root) | RFC 9728 protected resource metadata |
| `GET /.well-known/oauth-authorization-server` | RFC 8414 authorization server metadata |
| `GET /oauth/authorize` | Authorization endpoint. Redirects to the consent screen, `/oauth/consent` |
| `POST /oauth/token` | `authorization_code` and `refresh_token` grants |
| `POST /oauth/revoke` | RFC 7009 token revocation |
| `POST /oauth/register` | RFC 7591 dynamic client registration |
| `POST /mcp` | MCP Streamable HTTP endpoint. Stateless, JSON responses, 1 MiB body limit |
| `OPTIONS /mcp` | CORS preflight, answered without credentials |
| `GET`, `HEAD`, `DELETE`, `PUT`, `PATCH` on `/mcp` | `405 Method Not Allowed` with `Allow: POST, OPTIONS`, before authentication |

The server keeps no sessions and opens no event stream, so there is no `GET` stream and no session to delete.

## Unauthenticated `POST /mcp`

A request with no token gets `401` with no error attribute:

```
WWW-Authenticate: Bearer scope="mcp:read mcp:call", resource_metadata="<origin>/.well-known/oauth-protected-resource/mcp"
```

The `scope` attribute comes first and `resource_metadata` second. Clients should not depend on the order.

## Scopes and tools

| Scope | Meaning | Tools |
| --- | --- | --- |
| `mcp:read` | View calls, transcripts, recordings and profiles | `get_profiles`, `list_calls`, `get_call`, `get_transcript`, `get_recording` |
| `mcp:call` | Place and stop phone calls | `make_call`, `hangup_call` |

`make_call` and `hangup_call` need both scopes. A token without `mcp:read` is refused with `403` and `error="insufficient_scope"` before the MCP transport runs. A token that lacks `mcp:call` gets `insufficient_scope` from the tool.

The tool names, input schemas and output schemas are listed by the server's MCP `tools/list` response.

`make_call` is queued and dialed asynchronously. It returns the `call_id`, `status: "queued"` and `created_at`. A repeated request with the same `idempotency_key` returns the call's current status, which may already be later than `queued`. Poll `get_call` for the current status.

Tool errors are returned as a result with `isError` set. The text uses the service envelope `{"error":{"code","message"}}`. Internal causes are logged on the server and never returned. Input that fails the tool's schema is reported with a message that names the rule. That message is not the service envelope.

## Authorization code flow

- **Response type:** only `code`.
- **PKCE:** `S256` is required. A missing challenge or `plain` is rejected.
- **Codes:** valid for 60 seconds and single use. A used code fails with `invalid_grant` and revokes every token issued from it.
- **Authorization requests:** valid for 10 minutes.
- **Resource indicator (RFC 8707):** the request must carry exactly one `resource`, equal to `<origin>/mcp`. Otherwise the error is `invalid_target`. The token request's `resource` must match the grant. `/mcp` rejects a token for any other audience.
- **Issuer (RFC 9207):** every authorization response carries `iss=<origin>`, and the metadata advertises `authorization_response_iss_parameter_supported`.
- **Scopes:** unknown scopes are rejected with `invalid_scope`. Omitting `scope` requests both scopes.

## Tokens

- **Access tokens:** valid for 1 hour.
- **Refresh tokens:** valid for 30 days from issue. Each use rotates the token and sets a new 30-day expiry. An active client therefore keeps its grant. A grant ends when it is revoked, its user is deactivated, or its password is reset.
- **Reuse:** presenting a rotated refresh token revokes the whole grant.
- **Storage:** tokens, codes and authorization requests are random values. Only their SHA-256 hashes are stored.
- **Logging:** tokens, codes and verifiers are never logged.

Revoked and expired tokens and grants are kept as audit history.

## Clients

Only public clients (`token_endpoint_auth_method=none`) are supported. No client secret is issued.

**Client ID Metadata Documents.** A `client_id` that is an `https` URL with a path is fetched, and the document's `client_id` must match it. The fetch:

- allows public IP addresses only and follows no redirects,
- times out after 5 seconds,
- accepts at most 64 KiB of `application/json`,
- is cached for the `Cache-Control` max-age, by default 5 minutes and at most 1 hour.

A `client_id` longer than 2048 bytes is refused before any fetch. A failed fetch is remembered for 30 seconds. At most 8 fetches run at once across all clients.

**Dynamic registration.** Creates a public client with a random `client_id`. The limit is 20 registrations per 10 minutes per client address, IPv6 per /64. A request over the limit gets `429`. The total is capped at 10,000 dynamic clients. At the cap, the oldest unused client that is more than 24 hours old is evicted. If none qualifies, the server returns `503 temporarily_unavailable`. Registered names are self-declared and shown as unverified on the consent screen.

**Redirect URIs.** Compared as exact strings with the registered list. Each must be `https`, or `http` on a loopback host, with no fragment, userinfo or wildcard. For a loopback URI only the port may differ at runtime (RFC 8252, section 7.3). An unknown client or unregistered redirect URI gets an error page, never a redirect.

## Rate limits

| Limit | Value | Response |
| --- | --- | --- |
| `GET /oauth/authorize` | 60 requests per minute per client address (IPv6 per /64) | `429`, `Retry-After`, `temporarily_unavailable`, and no redirect |
| Dynamic registration | 20 per 10 minutes per client address (IPv6 per /64) | `429` |
| Total dynamic clients | 10,000 | `503 temporarily_unavailable` when no client can be evicted |

Limits are per process and reset on restart.

## Headers and CORS

Metadata, token, revocation and registration endpoints send `Access-Control-Allow-Origin: *` without credentials. `/mcp` does the same, allows only `POST, OPTIONS`, and allows these request headers by name: `Authorization, Content-Type, Mcp-Protocol-Version, Mcp-Method, Mcp-Name`. It exposes only `WWW-Authenticate`. The bearer header is named explicitly because a wildcard does not cover `Authorization`. No other route sends CORS headers.

## Connected apps and consent API

- `GET /api/oauth/grants` lists the signed-in user's live grants. It returns `client_name`, `scopes`, `created_at` and `last_used_at`.
- `DELETE /api/oauth/grants/{id}` revokes a grant and returns `204`. A grant owned by another user returns `404`. The action is audited as `oauth.grant_revoked`.
- The consent API requires a session and the CSRF token. The identity comes only from the validated session.

## Implementation

CallHarbor implements its own token issuance, rotation, reuse detection, grant storage, bearer validation, client metadata resolution and dynamic registration. It does not run a full OpenID Provider.

## Verified and not verified

Verified by the automated test suite, against the running application and real HTTP handlers:

- The full flow through the running server: discovery, dynamic registration, sign-in, consent, code exchange, refresh rotation and revocation.
- Negative cases: wrong or missing `resource`, audience mismatch, insufficient scope, redirect mismatch, code reuse, missing or `plain` PKCE, wrong verifier, revoked tokens, refresh reuse, disabled users, denied consent, cross-user grant access, and missing session or CSRF on the consent API.
- Client ID Metadata Documents from a local TLS test server.
- The consent screen and Connected apps page in a browser.

Not verified: a connection from the ChatGPT or Claude user interfaces, or from any other hosted MCP client.
