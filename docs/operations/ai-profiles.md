# AI profiles

An AI profile tells CallHarbor how to reach a voice AI provider for a call. It holds the protocol, the endpoint, the model, the voice, the instructions, optional non-secret headers, and either an API key or a ChatGPT account sign-in. Each user manages their own profiles.

Each profile has one voice endpoint. CallHarbor checks the protocol and the audio capability. It does not check which account or plan sits behind the endpoint. Separately billed AI APIs are outside the supported scope (see [architecture](../architecture.md#boundaries-and-limitations)).

## Before you start

1. Sign in to the web UI and open **AI profiles**.
2. Have one of these ready:
   - An API key for a voice endpoint, or
   - A ChatGPT account that you are allowed to use for voice (see [ChatGPT account](#chatgpt-account-sign-in-with-chatgpt)).
3. For an API key, the server needs a master key. Without it, the server cannot store keys or ChatGPT sign-ins. See [secrets.md](secrets.md).
4. The endpoint must be reachable from the **server**, not from your browser.
5. Validation opens a live provider session. The provider may bill for it. Check your provider's billing before you validate often.

## Choose a protocol

The protocol is always chosen explicitly. CallHarbor never infers it from the model name or the URL.

| Protocol | Label in the UI | Endpoint | Notes |
| --- | --- | --- | --- |
| `realtime_ws` | Realtime (WebSocket) | The Realtime WebSocket endpoint, typically `wss://…/v1/realtime` | CallHarbor adds the model as a `model` query parameter. Do not put `model` in the URL yourself |
| `live_ws` | GPT-Live (WebSocket) | The GPT-Live endpoint, typically `wss://…/v1/live/sessions` | No query string. CallHarbor sends the model in the first `session.start` message |

A model ID is only a string to CallHarbor. A gateway alias does not select a protocol and does not prove compatibility. Test the endpoint, model and protocol together. For the protocol details, see the [capability matrix](../protocol/FEASIBILITY.md#3-voice-protocol-capability-matrices).

## Create a profile

1. Open **AI profiles** and choose **New AI profile**.
2. Enter a **Name**. Names are unique for your account.
3. Under **Credentials**, choose **API key** or **ChatGPT account**.
4. Choose a **Protocol**. For a ChatGPT account, the protocol is forced to **GPT-Live (WebSocket)**.
5. Enter the **Endpoint URL**, the **Model** and the **Voice**. The model and voice are both required.
6. Set **Handshake timeout (seconds)**. The default is 10.
7. Optional: enter **Instructions**, and add **Custom headers** under the form's headers section.
8. For an API key, enter the **API key**. Choose **Create profile**.

Expected: the profile appears in **Your AI profiles** with the connection status **Not checked**. Validate it before you use it for a call (see [Validation](#validation)).

Saving an existing profile resets its status to **Not checked** as well.

### Fields

| Field | Rules |
| --- | --- |
| `name` | Required. 1 to 128 characters. Unique per owner. A duplicate returns `409 conflict` |
| `protocol` | `realtime_ws` or `live_ws`. Explicit only |
| `endpoint_url` | 8 to 2048 characters. Use `wss://`. `ws://` is accepted only for `localhost`, `127.0.0.1` or `[::1]`. The `live_ws` URL takes no query string |
| `model` | Required. Up to 256 characters |
| `voice` | Required. Up to 128 characters. Sent to the provider |
| `instructions` | Up to 8192 bytes |
| `handshake_timeout_seconds` | A whole number from 2 to 30. Default 10. It bounds the WebSocket handshake and the validation probe |
| `api_key` | Write-only. Stored encrypted with the master key. The response shows only `has_api_key`. See [secrets.md](secrets.md) |
| `api_secret_id` | Binds an existing API key secret that you own |
| `credential_source` | `api_key` (default) or `chatgpt`. See [ChatGPT account](#chatgpt-account-sign-in-with-chatgpt) |
| `model_source` | `manual` (default) or `discovered`. Records whether the model came from your ChatGPT model list. It does not change how the model is sent |
| `headers` | Write-only object of custom header values. Up to 16 headers. Each value is up to 1024 bytes and may not contain line breaks. Names must be valid HTTP header names. Reserved names are refused, including `Authorization`, `Host`, `Connection`, `Upgrade`, `Transfer-Encoding`, `Content-Length`, `TE`, `Trailer` and the `Sec-WebSocket-*` headers. The response shows only the sorted `header_names` |

The response also includes `is_default`, `connectivity_status` (`unknown`, `verified` or `failed`), `connectivity_reason`, `connectivity_checked_at` and `primary_transport`. It never includes a key value, a secret id or a header value.

### Updating a profile

- `api_key` is a string: replace the key. The old key is deleted when nothing else uses it.
- `api_key` or `api_secret_id` is omitted: keep the current key.
- `"api_secret_id": null`: remove the key. It is deleted when nothing else uses it.
- `headers` is omitted: keep the current headers. An object replaces them.
- `handshake_timeout_seconds` is omitted: keep the current value.

In the form, a stored key shows **Key stored. Leave the field blank to keep it.** The stored headers are not shown, and **Keep** keeps them.

Any update resets the connection status to **Not checked**. Changing the default does not.

## Validation

**Validate connection** runs a probe on one profile. The probe:

- Resolves the profile the same way a call does.
- Requests the same protocol and audio format that a call uses (PCMU 8 kHz, two-party transcript).
- Opens a provider session, checks the startup reply, and closes the session.
- Sends no audio and no response request. It never falls back to another protocol.
- Places no call.

A `live_ws` session closes with `session.close` and waits up to 5 seconds for `session.closed`. If the acknowledgement does not arrive, the result still stands. The server logs a warning with the profile id only. A `realtime_ws` session closes with a plain socket close.

Validation writes the result to the profile and writes an audit row.

### What a verified result shows

A verified result means the provider accepted the session and its startup reply matched what CallHarbor asked for:

- `realtime_ws`: the `session.updated` reply matches the session type, the audio format, audio output, server voice activity detection that creates and interrupts responses, the report tool and `tool_choice` auto. The model is not compared, because the provider may resolve an alias to a snapshot.
- `live_ws`: `session.started` echoes the same model and audio format. Delegation must be absent, `null` or `client`, and `triggers` must be empty. A reply that hands the session to a paid backend is refused.

A verified result does not show:

- That the model produces audio.
- That voice activity detection responds to real caller speech.
- That the model calls the report tool.
- That no delegation or backend is used later in the call.
- How the provider bills the session.
- That a call will work or that call quality is acceptable.

A verified profile is not required for a call. `make_call` does not check the AI profile's connection status. A call that uses an unverified profile can still reach dialing and then fail with `ai_dial_failed`. Validate before use, but do not treat the status as a guarantee.

### Validation and errors

The response is `{profile_id, connectivity_status, connectivity_reason, checked_at}`. A failed check returns `200` with `connectivity_status: "failed"` and one of the reason codes below. Provider text is never returned or stored.

| Reason | Meaning | What to check |
| --- | --- | --- |
| `no_api_key` | No key is linked to the profile | Add a key and save |
| `secrets_unavailable` | The server has no master key | Ask the administrator to check the master key |
| `endpoint_blocked` | The address is private, loopback, link-local or metadata, and is not listed in `CALLHARBOR_AI_PRIVATE_NETWORKS` for this owner | See [Private provider networks](#private-provider-networks) |
| `unreachable` | The connection was refused or could not be made. For a ChatGPT profile, a temporary token refresh failure also reports this | Check the endpoint and that the server can reach it |
| `timeout` | The handshake did not finish within `handshake_timeout_seconds` | Raise the timeout, or check the endpoint |
| `auth_rejected` | The provider refused the key or token (HTTP 401 or 403 on the upgrade) | Check the key |
| `not_websocket` | The endpoint answered with a plain HTTP status that is not 401 or 403 | Check the URL and the protocol |
| `protocol_mismatch` | The endpoint speaks a different protocol from the one the profile selects | Check the protocol |
| `capability_mismatch` | The endpoint cannot meet the audio requirements | Check the endpoint and its audio support |
| `provider_rejected` | The provider sent an error during the startup handshake | Check the model and voice |
| `chatgpt_not_connected` | No usable ChatGPT sign-in. Only for a ChatGPT profile | Connect ChatGPT |
| `chatgpt_reauth_required` | The saved ChatGPT sign-in must be repeated. Only for a ChatGPT profile | Reconnect ChatGPT |

Validation limits:

- One validation runs per owner at a time. A second request returns `429 rate_limited` with "A validation is already running. Wait for it to finish, then try again."
- Eight validations run across the installation. A request over that limit returns `429 rate_limited` with "The server is busy checking connections. Try again shortly."
- If the profile changes while a check runs, the result is discarded and the response is `409 conflict`. The stored status does not change.
- Validation does not need `CALLHARBOR_PUBLIC_URL`.

## Default and the call path

`make_call` chooses the AI profile in this order:

1. The caller's default profile, when one is set.
2. The only profile, when the caller has exactly one.
3. Otherwise the call is refused:
   - `ai_profile_required` when the caller has no profiles.
   - `ai_profile_ambiguous` when the caller has several profiles and no default. The message asks the caller to choose a default AI profile.

Owners with their own profiles always use these steps. Granted profiles are not considered for them.

A user with no profiles of their own uses the profiles an administrator has shared with them:

1. The installation default, when it is one of the granted profiles.
2. Otherwise the only granted profile.
3. Otherwise `ai_profile_ambiguous` (several granted profiles and no installation default among them), or `ai_profile_required` when none is granted.

Set a default with `PUT /api/v1/ai-profiles/{profile_id}/default`. Deleting the default leaves no default.

### Sharing an AI profile

An administrator can share a profile they own with another active user by granting it. Only that administrator can grant, revoke or list grants on the profile.

- Another administrator gets `404 not_found`. A non-administrator gets `403 forbidden`.
- Each grant action writes an audit row: `ai_profile.grant`, `ai_profile.revoke` or `ai_profile.grants_list`. A refused attempt is recorded with outcome `denied`.
- A grantee sees the profile in their list with `"access": "granted"` and only non-secret fields. The owner sees `"access": "owner"`.
- A grantee cannot read, update, delete, validate or set the default on the profile. Those calls return `404`.
- The grantee's calls use the **owner's** key. The key, endpoint, headers and instructions are never shown to the grantee.
- Revoking a grant, demoting the owner from administrator, or deactivating the owner or the grantee stops new calls at once. A live call continues until it ends. A demoted or deactivated owner keeps the grant rows, so restoring the owner restores access.
- A `chatgpt` profile is never shared. A grant attempt returns `400 invalid_input`.

#### Installation default

An administrator can set one installation default AI profile:

- `PUT /api/v1/admin/ai-profile-default` with `{"profile_id": "ai_…"}` sets it. `{"profile_id": null}` clears it.
- The profile must be owned by an active administrator. Otherwise the call returns `400 invalid_input`.
- The default applies only to a user who has no profiles of their own, and only when the profile is among that user's grants.
- Setting the default does **not** share the profile. Grants are the only way a user gains access.
- Each change writes an `ai_profile.installation_default` audit row.

A profile that a call references cannot be deleted. The delete returns `409 conflict` with "This profile is used by existing calls and cannot be deleted." The profile and its key stay in place.

## Private provider networks

By default, a provider endpoint cannot resolve to a private, loopback, link-local or cloud-metadata address. The check runs on the resolved address at connection time, so a DNS name that points at a private address is refused too. Redirects are not followed.

To allow a self-hosted gateway on a private network, list its address or prefix in `CALLHARBOR_AI_PRIVATE_NETWORKS`. This is an operator decision. List only networks you control.

Example:

```text
CALLHARBOR_AI_PRIVATE_NETWORKS=10.20.0.7/32,fd12:3456::/48
```

Rules:

- The variable is the outer bound. No UI or API can widen it.
- Use comma-separated IPv4 or IPv6 addresses or CIDR prefixes. Unset means none.
- IPv4 entries must be `/8` or narrower. IPv6 entries must be `/16` or narrower. Entries that cover all IPv4-mapped addresses are refused.
- Zone-scoped addresses, such as `fe80::1%eth0`, stop startup. Startup also stops on any entry that contains a translation prefix (NAT64 `64:ff9b::/96` and `64:ff9b:1::/48`, 6to4 `2002::/16`, or Teredo `2001::/32`). Those prefixes embed IPv4 addresses.
- Unspecified (`0.0.0.0`, `::`) and multicast addresses are always refused.
- A listed prefix allows only the addresses inside it. Listing `169.254.169.254/32` is the only way to reach a cloud metadata address, and the operator is responsible for that choice.
- List only the gateway host (for example `10.20.0.7/32`) or a narrow range that holds only your gateways. Do not list a range that also holds other services, databases or metadata endpoints. The allowlist applies to every owner it admits.
- The check runs on every call and every validation. A change takes effect on the next call.
- TLS to a private gateway over `wss://` uses the server's default system certificate roots. The gateway needs a certificate that a public CA issued for its host name. `ws://` is accepted only for loopback.

### Who may use private endpoints

An administrator chooses who may use the allowlist in the private endpoint access setting (`GET` and `PUT /api/v1/admin/ai-endpoint-policy`). See [admin.md](admin.md#sharing-ai-profiles-and-private-ai-endpoints).

- `administrators`: only a profile owned by an active administrator may reach a listed address. A user's profile on a listed address is refused at dial time, and validation reports `endpoint_blocked`. Public addresses are not affected. This is the default for a new installation.
- `all_users`: any profile owner may reach a listed address. An installation that was upgraded from an earlier version keeps this value until an administrator changes it.

**Recommended for installations where some users should not reach internal networks:** keep `administrators`, and share the administrator-owned gateway profile with the users who need it. If you switch from `all_users`, a user whose profile points at a private gateway is refused until that profile is moved to an administrator or shared through a grant.

## ChatGPT account (Sign in with ChatGPT)

A profile with `credential_source` `chatgpt` does not use an API key. It uses the access token from your own ChatGPT sign-in. CallHarbor stores that sign-in as one encrypted secret that only you can use, and refreshes it when needed.

> **Unverified.** The live voice path for a ChatGPT sign-in has not been verified. No test in this repository, and no run against a real ChatGPT account, shows that a ChatGPT-backed voice call works. It may be blocked upstream. See [FEASIBILITY.md section 6](../protocol/FEASIBILITY.md#6-unresolved-upstream-ambiguities), item R23. To check it on your installation, follow [ChatGPT manual verification](chatgpt-manual-verification.md).

This is a preview. The connection is managed in the **ChatGPT account** section of the web UI. The REST routes are in [api.md](api.md#chatgpt-account).

### Connect

1. In **ChatGPT account**, choose **Continue with ChatGPT**. A new tab opens on the ChatGPT sign-in page.
2. Sign in to ChatGPT and approve access.
3. The browser then tries to open `http://127.0.0.1:1455/auth/callback`. That page does not load, and that is expected. The redirect points at the browser's own computer, not at CallHarbor.
4. Copy the full address from the browser's address bar. It starts with `http://127.0.0.1:1455/auth/callback`.
5. Paste it into **Callback address** and submit.

Expected: the status changes to **connected**, and the email of the signed-in account appears. Paste-back with CallHarbor running on a remote server has not been verified.

Rules:

- A sign-in attempt is valid for 10 minutes. After that, the pasted address is refused with `400 invalid_input`. Start again.
- Each attempt can be used once. A pasted address that was already used, does not match the attempt, or reports `access_denied` is refused. Start again.
- No more than 5 sign-ins can be waiting per owner. A sixth start returns `429 rate_limited`.
- A sign-in for a different ChatGPT account than the saved one is refused with `409 conflict` and the message "This is a different ChatGPT account. Disconnect first to switch accounts." This rule also applies to a reconnect from `reauth_required` or `plan_usage_disabled`.

### Status

`GET /api/v1/chatgpt-connection` returns `status`, `email`, `connected_at`, `access_expires_at` and `plan_usage_enabled`.

| Status | Meaning | What to do |
| --- | --- | --- |
| `not_connected` | No sign-in is saved | Continue with ChatGPT |
| `connected` | A usable sign-in is saved | Nothing |
| `reauth_required` | The saved sign-in can no longer be refreshed | Reconnect |
| `plan_usage_disabled` | The sign-in did not grant plan usage | Reconnect, and allow CallHarbor to use your ChatGPT plan |
| `disconnected` | You disconnected the account | Continue with ChatGPT to connect again |

When the status is `reauth_required` or `plan_usage_disabled`, the button reads **Reconnect**. It uses the same steps as connecting. The account must be the saved one.

### Plan usage

CallHarbor asks for a plan-usage permission. If a sign-in does not grant it:

- The sign-in is not kept. CallHarbor keeps the account identity, stores no credentials, and asks ChatGPT to revoke the new grant. If the revocation request fails, remove CallHarbor in ChatGPT Settings.
- The status is `plan_usage_disabled`. ChatGPT-backed profiles fail with `chatgpt_reauth_required` until you reconnect and approve plan usage.

If ChatGPT drops plan usage from an existing sign-in during a token refresh, the status also becomes `plan_usage_disabled`, and ChatGPT-backed profiles fail until you reconnect.

### Disconnect

Choose **Disconnect**, then confirm in **Disconnect ChatGPT**.

- CallHarbor always deletes the saved credentials on its side.
- It asks ChatGPT to revoke the refresh token and reports the result as `remote_revocation`:
  - `confirmed`: ChatGPT confirmed the revocation.
  - `unconfirmed`: CallHarbor could not confirm it. Remove CallHarbor in your ChatGPT Settings yourself.
  - `not_needed`: there was no sign-in to revoke.
- ChatGPT-backed profiles stop working until you connect again.
- Disconnect also clears the saved client registration and account identity. The next sign-in is a fresh registration and may complete with a different ChatGPT account. This is how you switch accounts. A reconnect after disconnect may leave an extra entry in your ChatGPT settings.

### Who can use it

- **Per user.** Each user connects their own account. A `chatgpt` profile always uses its owner's sign-in. Anyone else gets `404 not_found`.
- **Owner only.** The sign-in is stored as one encrypted secret and is never returned. A `chatgpt` profile is never shared and never the installation default. See [secrets.md](secrets.md#chatgpt-credentials).
- **No key fallback.** A `chatgpt` profile never falls back to an API key or to another model.

### Create a ChatGPT profile

Set `credential_source` to `chatgpt`. Then:

- `protocol` must be `live_ws`. Any other protocol returns `400 invalid_input`.
- `api_key` and `api_secret_id` must be absent or `null`. A stored key reference is removed on save.
- `endpoint_url` must use `wss` and the configured ChatGPT API host. In production that is `wss://api.openai.com/v1/live/sessions`. The form pre-fills that address when the field is empty. Any other host returns `400 invalid_input`, so the token is never sent to another host.
- A profile that already has grants or is the installation default cannot be changed to `chatgpt`. The update returns `409 conflict`: "This profile is shared or is the installation default. Remove its grants and the default before it uses ChatGPT."

### Models

The model list comes from `GET /api/v1/chatgpt-connection/models`. The server asks ChatGPT which models your account can use, keeps those marked for listing, and keeps ChatGPT's order. Choose **Refresh models** to fetch a fresh list.

- Pick a model from the list, or choose **Enter a model ID manually** and type one. A picked model is recorded as `discovered`. A typed model is recorded as `manual`.
- A stored model that is not in the current list stays selected and shows as "(not in current list)". Its availability is unverified.
- The response always includes `voice_capability: "unverified"`. ChatGPT's list has no voice flag. **A listed model is not proof that it supports voice.**
- `live_ws` requires a model. There is no default.
- Listing needs a connected sign-in. Without one the route returns `409 conflict`. If ChatGPT cannot be reached, it returns `503 unavailable`. If ChatGPT rejects the saved sign-in during the list request, the status moves to `reauth_required` and the route returns `409 conflict`.

### Validation reasons for ChatGPT profiles

Validating a `chatgpt` profile runs the same probe as any other profile (see [Validation](#validation)). Two reasons apply only to ChatGPT:

| Reason | Meaning | What to do |
| --- | --- | --- |
| `chatgpt_not_connected` | No usable sign-in | Connect ChatGPT |
| `chatgpt_reauth_required` | The saved sign-in must be repeated | Reconnect ChatGPT |

Other ChatGPT outcomes:

- A temporary refresh failure is reported as `unreachable`. The saved sign-in is kept, and the next call or validation tries the refresh again.
- The routes return `503 unavailable` with "ChatGPT could not be reached. Try again shortly." when ChatGPT cannot be reached.
- The routes return `503 unavailable` with "ChatGPT sign-in is not configured correctly on this server." when ChatGPT rejects this server's client. The server logs it at error level. The saved sign-in is kept.
- The routes return `503 unavailable` with "CallHarbor cannot store credentials right now. Check the server's master key configuration." when credentials cannot be stored. ChatGPT is not at fault.
- A missing or unreadable saved credential, or one without plan usage, is `chatgpt_reauth_required`.

A `chatgpt` profile with no usable sign-in fails at setup, the same way a profile with no key does. No other credential is tried.

## Not verified live

These items are not verified by any test in this repository or by any run against a live provider:

- Live voice through a ChatGPT sign-in (R23). Validation and a short call are the only checks. See [ChatGPT manual verification](chatgpt-manual-verification.md).
- Whether a listed ChatGPT model supports voice.
- Paste-back sign-in with CallHarbor running on a remote server.
- That a verified profile produces audio, that voice activity detection works on real speech, or that the model calls the report tool.
- Billing and entitlement for any provider or plan.
- Call quality with any hosted provider.

## Reference

### Routes

All routes use the browser session. Changes also need the `X-CSRF-Token` header. A profile owned by another user returns `404 not_found`, the same as a profile that does not exist.

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/v1/ai-profiles` | The caller's profiles and profiles granted to the caller |
| `POST` | `/api/v1/ai-profiles` | Create a profile. The first profile becomes the default |
| `GET` | `/api/v1/ai-profiles/{profile_id}` | One profile |
| `PUT` | `/api/v1/ai-profiles/{profile_id}` | Update a profile. Resets its connection status to `unknown` |
| `DELETE` | `/api/v1/ai-profiles/{profile_id}` | Delete a profile that no call references |
| `PUT` | `/api/v1/ai-profiles/{profile_id}/default` | Make this profile the default |
| `POST` | `/api/v1/ai-profiles/{profile_id}/validate` | Run the connection check. Places no call |
| `GET` | `/api/v1/ai-profiles/{profile_id}/grants` | List grants (owner administrator only) |
| `PUT` | `/api/v1/ai-profiles/{profile_id}/grants/{user_id}` | Grant a profile to an active user. Repeating it is safe |
| `DELETE` | `/api/v1/ai-profiles/{profile_id}/grants/{user_id}` | Revoke a grant. A missing grant returns `404` |
| `GET` | `/api/v1/admin/ai-profile-default` | Read the installation default (administrator) |
| `PUT` | `/api/v1/admin/ai-profile-default` | Set or clear the installation default (administrator) |
| `GET` | `/api/v1/admin/ai-endpoint-policy` | Read the private endpoint access setting (administrator) |
| `PUT` | `/api/v1/admin/ai-endpoint-policy` | Set `{"access": "administrators" \| "all_users"}` (administrator) |

Profile ids have the form `ai_` followed by 22 base64url characters. The server generates them. A request that sends `id` returns `400 invalid_input`.

`/api/ai-profiles` is a deprecated alias for the same handlers. The web UI uses `/api/v1/ai-profiles`. Use the `/api/v1` paths in new code.

### Errors

Every error body is `{"error":{"code","message"}}`. Messages are fixed English strings. They never contain provider text, input echoes or secrets.

| Case | Status | `code` |
| --- | --- | --- |
| No session | 401 | `unauthenticated` |
| Missing or wrong CSRF token | 403 | `forbidden` |
| Profile not found or not owned, or a grant not found | 404 | `not_found` |
| Duplicate name, profile in use, stale validation, or a state conflict | 409 | `conflict` |
| Invalid JSON, unknown field, client `id`, a field failing validation, non-JSON content type, or a refused grant, default or ChatGPT change | 400 | `invalid_input` |
| A validation or ChatGPT sign-in already running or too many waiting | 429 | `rate_limited` |
| Master key missing, validation disabled, or ChatGPT not reachable | 503 | `unavailable` |
| Internal failure | 500 | `internal` |

### Audit

Create, update, delete, default and validate each write one audit row: `ai_profile.create`, `ai_profile.update`, `ai_profile.delete`, `ai_profile.default` and `ai_profile.validate`. The outcome is `success`, `denied` or `failed`. The row never records a key, header value, endpoint, instruction text or provider message.

ChatGPT sign-in writes `chatgpt_connection.connect`, `chatgpt_connection.authorize`, `chatgpt_connection.disconnect`, `chatgpt_connection.reauth_required` and `chatgpt_connection.plan_usage_disabled`.

### Local test simulator

`scripts/voicesim` is a loopback-only stand-in for the voice providers. Use it to test profiles without a paid provider. It is test tooling, not a provider.

- `VOICESIM_API_KEY` is required and must be at least 16 bytes. Every route requires it as a Bearer token.
- `VOICESIM_LISTEN` defaults to `127.0.0.1:4180`. It must be a loopback IP address. Host names are refused.
- Routes: `/v1/realtime`, `/v1/live/sessions` (no query string), `/v1/text-only` (plain HTTP) and `/v1/stall` (accepts the upgrade and then sends nothing).
- `GET /_sim/observations` lists recorded connections without secrets. `PUT /_sim/reset` clears them.

Use an endpoint such as `ws://127.0.0.1:4180/v1/realtime`. Loopback is a private destination, so list it: `CALLHARBOR_AI_PRIVATE_NETWORKS=127.0.0.1/32`. Without that, validation reports `endpoint_blocked`.
