# AI profiles

An AI profile tells CallHarbor how to reach a voice AI provider for a call. It holds the protocol, the endpoint, the model, the voice, the instructions, optional custom headers, and either an API key or a ChatGPT account sign-in. Each user manages their own profiles in **AI profiles**.

Each profile has one voice endpoint. CallHarbor checks the protocol and the audio capability. It does not check which account or plan sits behind the endpoint. Separately billed AI APIs are outside the supported scope (see [architecture](../architecture.md#boundaries-and-limitations)).

## Before you start

1. Sign in to the web UI and open **AI profiles**.
2. Have one of these ready:
   - An API key for a voice endpoint, or
   - A ChatGPT account that you are allowed to use for voice (see [ChatGPT account](#chatgpt-account-sign-in-with-chatgpt)).
3. The server needs its master key. Without it, the server cannot store keys or ChatGPT sign-ins. See [secrets.md](secrets.md).
4. The endpoint must be reachable from the **server**, not from your browser.
5. Validation opens a live provider session. The provider may bill for it. Check your provider's billing before you validate often.

## Choose a protocol

The protocol is always chosen by you. CallHarbor never infers it from the model name or the URL.

| Protocol | Label in the UI | Endpoint | How CallHarbor connects |
| --- | --- | --- | --- |
| `realtime_ws` | Realtime (WebSocket) | A Realtime WebSocket endpoint, typically `wss://…/v1/realtime` | Adds the model as a `model` query parameter. Do not put `model` in the URL yourself |
| `live_ws` | GPT-Live (WebSocket) | A GPT-Live session endpoint, typically `wss://…/v1/live/sessions` | No query string. Sends the model in the first `session.start` message |

Practical rule: match the protocol to the endpoint's documentation. A `/v1/realtime` endpoint takes **Realtime (WebSocket)**. A `/v1/live/sessions` endpoint takes **GPT-Live (WebSocket)**. If validation reports `protocol_mismatch`, the usual cause is the wrong protocol. A **ChatGPT account** profile always uses **GPT-Live (WebSocket)**.

The choice also changes what CallHarbor can report after a call:

- **Realtime (WebSocket)**: the model can report whether the task succeeded, and can report that it reached voicemail.
- **GPT-Live (WebSocket)**: the model has no way to report either. The task outcome of an answered call is `unknown`, with the reason `assessment_unsupported`.

A model ID is only a string to CallHarbor. A gateway alias does not select a protocol and does not prove compatibility. Test the endpoint, model and protocol together. For the protocol details, see the [capability matrix](../protocol/FEASIBILITY.md#3-voice-protocol-capability-matrices).

## Create a profile

1. Open **AI profiles** and choose **New AI profile**.
2. In **Name**, enter a name. Names are unique for your account.
3. Under **Credentials**, choose **API key** or **ChatGPT account**.
   - With **ChatGPT account**, the API key field is hidden, **Protocol** changes to **GPT-Live (WebSocket)** and is disabled, and **Endpoint URL** is filled with `wss://api.openai.com/v1/live/sessions` if it is empty.
4. Choose a **Protocol**, if you chose **API key**.
5. Enter **Endpoint URL**, **Model** and **Voice**. Model and voice are both required.
6. Set **Handshake timeout (seconds)**. The default is 10.
7. Optional: enter **Instructions**, and add headers under **Custom headers** with **Add header**.
8. With **API key**, enter the key in the API key field.
9. Choose **Create profile**.

Expected: the profile appears under **Your AI profiles** with the status **Not checked**. The first profile you create is also marked **Default**.

Validate the profile before you use it for a call. See [Validation](#validation).

To edit a profile, choose **Edit**, change the fields and choose **Save changes**. Any save resets the status to **Not checked**. A stored key shows **Key stored. Leave the field blank to keep it.** Leave the field blank to keep the key. For how each field updates the stored values, see [Updating a profile](#updating-a-profile) in the reference.

### Fields

| Field | Rules |
| --- | --- |
| Name | Required. 1 to 128 characters. Unique for your account |
| Protocol | **Realtime (WebSocket)** or **GPT-Live (WebSocket)**. Chosen by you. Fixed to GPT-Live for a ChatGPT account |
| Endpoint URL | 8 to 2048 characters. Use `wss://`. `ws://` is accepted only for `localhost`, `127.0.0.1` or `[::1]`. A GPT-Live URL takes no query string |
| Model | Required. Up to 256 characters. For a ChatGPT account, choose from the list or enter a model ID |
| Voice | Required. Up to 128 characters. Sent to the provider |
| Instructions | Up to 8192 bytes |
| Handshake timeout (seconds) | A whole number from 2 to 30. Default 10. It bounds the WebSocket handshake and the validation check |
| API key | Stored encrypted with the master key. The key is never shown again. See [secrets.md](secrets.md) |
| Custom headers | Up to 16 headers. Each value is up to 1024 bytes and may not contain line breaks. Names must be valid HTTP header names. Reserved names are refused, including `Authorization`, `Host`, `Connection`, `Upgrade`, `Transfer-Encoding`, `Content-Length`, `TE`, `Trailer` and the `Sec-WebSocket-*` headers. Stored header values are not shown |

## Validation

**Validate connection** runs a check on one profile. The check:

- Resolves the profile the same way a call does.
- Requests the same protocol and audio format that a call uses (PCMU 8 kHz, two-party transcript).
- Opens a provider session, checks the startup reply, and closes the session.
- Sends no audio and no response request. It never falls back to another protocol.
- Places no call.

To run it:

1. In **AI profiles**, choose **Validate connection** on the profile.
2. Wait while the button reads **Validating...**.

Expected: the page shows a notice. It reads `NAME is verified.` or `NAME could not be verified.` followed by the reason. The profile's badge changes to **Verified** or **Failed**, and **Last checked** shows the time. On **Failed**, the card repeats the reason. The reason messages are listed under [Validation and errors](#validation-and-errors).

Validation writes the result to the profile and writes an audit row.

### What a verified result shows

A verified result means the provider accepted the session and its startup reply matched what CallHarbor asked for:

- **Realtime (WebSocket)**: the `session.updated` reply matches the session type, the audio format, audio output, server voice activity detection that creates and interrupts responses, the report tool and automatic tool choice. The model is not compared, because the provider may resolve an alias to a snapshot.
- **GPT-Live (WebSocket)**: `session.started` echoes the same model and audio format. Delegation must be absent, `null` or `client`, and triggers must be empty. A reply that hands the session to a paid backend is refused.

A verified result does not show:

- That the model produces audio.
- That voice activity detection responds to real caller speech.
- That the model calls the report tool.
- That no delegation or backend is used later in the call.
- How the provider bills the session.
- That a call will work or that call quality is acceptable.

A verified profile is not required for a call. A call does not check the profile's status. A call with an unverified profile can still reach dialing and then fail with `ai_dial_failed`. Validate before use, but do not treat the status as a guarantee.

### Validation and errors

A failed check shows one of these reasons. The message on the card and in the notice is the one in the middle column.

| Reason | Message shown | What to check |
| --- | --- | --- |
| `no_api_key` | No API key is stored for this profile. Add a key and save the profile. | Enter a key and choose **Save changes** |
| `secrets_unavailable` | The server cannot open stored keys. Ask the administrator to check the master key. | Ask the administrator |
| `endpoint_blocked` | The endpoint resolves to a private address that this server does not allow. | See [Private provider networks](#private-provider-networks) |
| `unreachable` | The endpoint could not be reached. | Check the endpoint and that the server can reach it. A temporary ChatGPT token refresh failure shows this too. Validate again later |
| `timeout` | The endpoint did not finish the handshake in time. | Raise the handshake timeout, or check the endpoint |
| `auth_rejected` | The provider rejected the API key. | Check the key. A ChatGPT account profile shows the same text when the provider refused its sign-in token. Reconnect ChatGPT |
| `not_websocket` | The endpoint did not accept a WebSocket connection. Check the URL. | Check the URL and the protocol |
| `protocol_mismatch` | The endpoint speaks a different protocol from the one this profile selects. | Check the protocol |
| `capability_mismatch` | The endpoint cannot meet the audio requirements of this protocol. | Check the endpoint and its audio support |
| `provider_rejected` | The provider rejected the session during startup. | Check the model and voice |
| `chatgpt_not_connected` | Connect your ChatGPT account first. | See [Connect](#connect) |
| `chatgpt_reauth_required` | Sign in with ChatGPT again. | See [Reconnect](#reconnect) |

Any other reason shows **The connection check failed.**

The reason is shown only with the **Failed** status. A verified profile shows no reason.

Errors from the validation request itself:

- If you start a check while another check of yours is running, the page shows **A validation is already running. Wait for it to finish, then try again.**
- If the installation is checking its maximum number of connections, the page shows **The server is busy checking connections. Try again shortly.**
- If you edit the profile during a check, the result is not saved. The page shows **The profile changed during the check, so the result was not saved. Validate again.** and reloads the list.
- If the server has validation turned off, the page shows **Validation is not available on this server.**

## Default and the call path

Each profile can be the default. A call uses the default when the caller has one.

To set the default:

1. In **AI profiles**, choose **Set as default** on the profile you want.

Expected: that profile shows the **Default** badge. The previous default loses it.

If you have two or more profiles and none is the default, the page shows **Calls are refused until you choose a default AI profile.** Choose one to clear it.

`make_call` chooses the AI profile in this order:

1. The caller's default profile, when one is set.
2. The only profile, when the caller has exactly one.
3. Otherwise the call is refused:
   - `ai_profile_required` when the caller has no profiles.
   - `ai_profile_ambiguous` when the caller has several profiles and no default.

Owners with their own profiles always use these steps. Granted profiles are not considered for them.

A user with no profiles of their own uses the profiles an administrator has shared with them:

1. The installation default, when it is one of the granted profiles.
2. Otherwise the only granted profile.
3. Otherwise `ai_profile_ambiguous` (several granted profiles and no installation default among them), or `ai_profile_required` when none is granted.

Deleting the default leaves no default. A profile that a call uses cannot be deleted. The page shows **This profile is used by existing calls and cannot be deleted.** The profile and its key stay in place.

### If a call fails at the AI step

When the AI connection fails at dial time, the call ends with `ai_dial_failed`. On the call page, open **Technical details**. It shows **Reason recorded** followed by the code `ai_dial_failed`.

## Sharing an AI profile

An administrator can share a profile they own with another active user. Only that administrator can grant, revoke or list grants on the profile. Sharing and the installation default are in the **Sharing** area of **Administration**.

To share a profile:

1. Open **Administration**, then **Sharing**.
2. Find the profile and choose **Share with users**.
3. In **User to share with**, choose the user, then choose **Share with user**.

Expected: the user appears in the list of users this profile is shared with.

To stop sharing, choose **Stop sharing with** and the username. Then choose **Stop sharing** to confirm, or **Keep sharing** to cancel. Choose **Hide sharing** to close the panel.

Rules:

- A grantee sees the profile under **Shared with you**, with only non-secret fields. The owner's key, endpoint, headers and instructions are never shown to the grantee.
- A grantee cannot edit, delete, validate or set the default on the profile.
- A grantee's calls use the **owner's** key.
- Revoking a grant, demoting the owner from administrator, or deactivating the owner or the grantee stops new calls at once. A live call continues until it ends. A demoted or deactivated owner keeps the grants, so restoring the owner restores access.
- A ChatGPT account profile is never shared.

### Installation default

An administrator can set one installation default AI profile, from **Administration** > **Sharing** > **Installation default AI profile**:

1. Choose the profile in the list. Choose **No default** to clear it.
2. Choose **Save default**.

Expected: the list shows the chosen profile, or **No default**.

- The default applies only to a user who has no profiles of their own, and only when the profile is among that user's grants.
- Setting the default does **not** share the profile. Grants are the only way a user gains access.
- Each change writes an audit row.

## Private provider networks

By default, a provider endpoint cannot resolve to a private, loopback, link-local or cloud-metadata address. The check runs on the resolved address at connection time, so a DNS name that points at a private address is refused too. Redirects are not followed.

> **Warning.** Allowing a private address lets CallHarbor's server connect to that address. Allow only a gateway that you control. The setting is an operator decision, made on the server, not in the web UI.

To allow a self-hosted gateway on a private network, the operator lists its address or prefix in the server setting `CALLHARBOR_AI_PRIVATE_NETWORKS`. See [configuration.md](configuration.md) for where to set it.

Example:

```text
CALLHARBOR_AI_PRIVATE_NETWORKS=10.20.0.7/32,fd12:3456::/48
```

Then choose who may use the allowlisted addresses:

1. Open **Administration**, then **Policies**.
2. Find **Private AI endpoints**.
3. Under **Who can use private AI endpoints**, choose **Administrators only** or **All users**.
4. Choose **Save endpoint access**. If you are switching to **Administrators only**, confirm with **Switch to administrators only**, or choose **Keep current setting**.

Expected: the setting shows your choice.

- **Administrators only**: only a profile owned by an active administrator may reach a listed address. A user's profile on a listed address is refused, and validation shows `endpoint_blocked`. Public addresses are not affected. This is the default for a new installation.
- **All users**: any profile owner may reach a listed address. An installation upgraded from an earlier version keeps this value until an administrator changes it.

**Recommended for installations where some users should not reach internal networks:** keep **Administrators only**, and share the administrator-owned gateway profile with the users who need it. If you switch from **All users**, a user whose profile points at a private gateway is refused until that profile is moved to an administrator or shared through a grant.

## ChatGPT account (sign in with ChatGPT)

A profile with the **ChatGPT account** credential does not use an API key. It uses the access token from your own ChatGPT sign-in. CallHarbor stores that sign-in as one encrypted secret that only you can use, and refreshes it when needed.

> **Unverified.** The live voice path for a ChatGPT sign-in has not been verified. No test in this repository, and no run against a real ChatGPT account, shows that a ChatGPT-backed voice call works. It may be blocked upstream. See [FEASIBILITY.md section 6](../protocol/FEASIBILITY.md#6-unresolved-upstream-ambiguities), item R23. To check it on your installation, follow [ChatGPT manual verification](chatgpt-manual-verification.md).

This is a preview. The connection is managed in the **ChatGPT account** section of the web UI.

### Status

The section shows one sentence under its heading:

| Status | Sentence shown | What to do |
| --- | --- | --- |
| Not connected | Not connected. Sign in with ChatGPT to let ChatGPT-backed AI profiles use your account. | Connect |
| Connected | Connected. | Nothing |
| Sign-in expired | Your ChatGPT sign-in has expired. Reconnect to keep using ChatGPT-backed AI profiles. | Reconnect |
| Plan usage not granted | Your ChatGPT sign-in did not grant plan usage. Reconnect and allow CallHarbor to use your ChatGPT plan. | Reconnect and allow plan usage |
| Disconnected | Disconnected. Sign in with ChatGPT to connect again. | Connect |

When connected, the section also shows **Account** with the email, or **Email not shared**, and **Plan usage** with a **Usage** link. The link opens ChatGPT in a new tab. CallHarbor does not read usage data.

### Connect

1. In **ChatGPT account**, choose **Continue with ChatGPT**. A new tab opens on the ChatGPT sign-in page. If the new tab does not open, choose **Open the ChatGPT sign-in page**.
2. Sign in to ChatGPT and approve access.
3. The browser then tries to open `http://127.0.0.1:1455/auth/callback`. The page does not load, and that is expected. The address points at the browser's own computer, not at CallHarbor.
4. Copy the full address from the browser's address bar. It starts with `http://127.0.0.1:1455/auth/callback`.
5. Under **Finish sign-in**, paste it into **Callback address** and choose **Finish sign-in**.

Expected: the status reads **Connected.**, and a notice reads **Connected as** and your email, or **Connected.**

A sign-in attempt is valid for 10 minutes. The section shows the time it stops under the **Callback address** field. After that time the pasted address is refused. Start again.

If the sign-in fails, the page shows one of these messages:

| Message | What to do |
| --- | --- |
| That sign-in could not be completed. Start again. | Start again from step 1. Any reply to the callback ends the attempt, even a failed one |
| Too many sign-in attempts. Wait a few minutes, then try again. | Wait, then start again |
| ChatGPT could not be reached right now. Try again in a moment. | Try again later |
| This is a different ChatGPT account. Disconnect first to switch accounts. | Disconnect, then connect the other account |

Rules:

- A sign-in attempt can be used once. A pasted address that was already used, does not match the attempt, or reports that access was denied is refused. Start again.
- No more than five sign-ins can be waiting for your account at once.
- A sign-in for a different ChatGPT account than the saved one is refused. Disconnect first.
- Paste-back with CallHarbor running on a remote server has not been verified.

### Reconnect

When the status sentence is the sign-in-expired sentence or the plan-usage sentence, the button reads **Reconnect**. It uses the same steps as **Connect**. The account must be the saved one.

A profile that fails validation with `chatgpt_reauth_required` shows **Sign in with ChatGPT again.** Reconnect, then validate again.

### Plan usage

CallHarbor asks ChatGPT for a plan-usage permission. If a sign-in does not grant it:

- CallHarbor keeps the account identity, stores no credentials, and asks ChatGPT to revoke the new grant. The page does not report the result. If CallHarbor still appears in your ChatGPT settings, remove it there.
- The status becomes **Plan usage not granted**. ChatGPT-backed profiles fail with `chatgpt_reauth_required` until you reconnect and approve plan usage.

If ChatGPT drops plan usage from an existing sign-in during a token refresh, the status also becomes **Plan usage not granted**, and ChatGPT-backed profiles fail until you reconnect.

### Disconnect

1. In **ChatGPT account**, choose **Disconnect**.
2. In the confirmation, read the warning and choose **Disconnect ChatGPT**. Choose **Keep connected** to cancel.

Expected: the status reads **Disconnected.** and the notice reads **Disconnected. ChatGPT-backed AI profiles can no longer make calls until you connect again.**

If ChatGPT does not confirm the removal, the page shows **CallHarbor signed out, but ChatGPT did not confirm that the connection was removed. To finish, open ChatGPT Settings and disconnect CallHarbor there.** Do that in ChatGPT's settings.

- CallHarbor always deletes its saved credentials.
- ChatGPT-backed profiles stop working until you connect again.
- Disconnect also clears the saved client registration and the account identity. The next sign-in is a fresh registration and may complete with a different ChatGPT account. This is how you switch accounts. A reconnect after disconnect may leave an extra entry in your ChatGPT settings.

### Models

A ChatGPT account profile chooses its model from your account's list, or takes a model ID you type.

1. Open **AI profiles** and choose **New AI profile**, then choose **ChatGPT account** under **Credentials**.
2. The **Model** select loads the list when the field opens, in ChatGPT's order. Choose **Refresh models** to load it again.
3. To type a model instead, choose **Enter a model ID manually**. The field is labeled **Model ID**. Choose **Choose from the list** to go back.

Expected: the select lists the models. A model picked from the list shows the note **Listed by your ChatGPT account. Voice support is not verified until you validate the profile.** A model typed by hand, or one not in the list, shows **Not in your account's list; availability is unverified.**

If the list cannot load, the field shows a message in place of the list:

- **Connect your ChatGPT account to choose a model from its list. You can still enter a model ID.** when the account is not connected.
- **Sign in with ChatGPT again to choose a model from its list. You can still enter a model ID.** when the sign-in must be repeated.
- **ChatGPT could not be reached right now. Try again in a moment.** when ChatGPT cannot be reached.

A listed model is not proof that it supports voice. The list has no voice flag. A stored model that is no longer in the list stays selected and is marked **(not in current list)**.

### Create a ChatGPT account profile

Follow [Create a profile](#create-a-profile) with **ChatGPT account** under **Credentials**. The protocol is fixed to **GPT-Live (WebSocket)**, and the endpoint defaults to `wss://api.openai.com/v1/live/sessions`. The profile needs no API key.

- The endpoint must use `wss` and the ChatGPT API host. Any other host is refused.
- A profile that is shared with another user, or is the installation default, cannot be changed to a ChatGPT account. The page shows **This profile is shared or is the installation default. Remove its grants and the default before it uses ChatGPT.**
- A ChatGPT account profile never falls back to an API key or to another model. A profile with no usable sign-in fails at setup, the same way a profile with no key does.

If the save is refused, the page shows **The AI profile is not valid. Check the fields and try again.** Check that the protocol is GPT-Live, the endpoint is the ChatGPT host, and no API key is set.

### Who can use it

- **Per user.** Each user connects their own account. A ChatGPT account profile always uses its owner's sign-in. Anyone else cannot see it.
- **Owner only.** The sign-in is stored as one encrypted secret and is never shown. A ChatGPT account profile is never shared and never the installation default. See [secrets.md](secrets.md#chatgpt-credentials).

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

The ChatGPT account routes are in [api.md](api.md#chatgpt-account).

Profile ids have the form `ai_` followed by 22 base64url characters. The server generates them. A request that sends `id` returns `400 invalid_input`.

The web UI uses `/api/v1/ai-profiles`. `/api/ai-profiles` is a deprecated alias for the same handlers. Use the `/api/v1` paths in new code.

### Updating a profile

- `api_key` is a string: replace the key. The old key is deleted when nothing else uses it.
- `api_key` or `api_secret_id` is omitted: keep the current key.
- `"api_secret_id": null`: remove the key. It is deleted when nothing else uses it.
- `headers` is omitted: keep the current headers. An object replaces them.
- `handshake_timeout_seconds` is omitted: keep the current value.

Any update resets the connection status to **Not checked**. Changing the default does not.

### Response fields

The response includes `is_default`, `connectivity_status` (`unknown`, `verified` or `failed`), `connectivity_reason`, `connectivity_checked_at`, `primary_transport`, `has_api_key`, `credential_source`, `model_source` and the sorted `header_names`. It never includes a key value, a secret id or a header value.

The validation response is `{profile_id, connectivity_status, connectivity_reason, checked_at}`. A failed check returns `200` with `connectivity_status: "failed"` and a reason code from the table in [Validation and errors](#validation-and-errors). Provider text is never returned or stored.

### Errors

Every error from these routes is `{"error":{"code","message"}}`. Messages are fixed English strings. They never contain provider text, input echoes or secrets. A wrong HTTP method on one of these paths gets the server's plain-text `405` instead, with no envelope.

| Case | Status | `code` |
| --- | --- | --- |
| No session | 401 | `unauthenticated` |
| Missing or wrong CSRF token | 403 | `forbidden` |
| Profile not found or not owned, or a grant not found | 404 | `not_found` |
| Duplicate name, profile in use, stale validation, or a state conflict | 409 | `conflict` |
| Invalid JSON, unknown field, client `id`, a field failing validation, non-JSON content type, or a refused grant, default or ChatGPT change | 400 | `invalid_input` |
| A validation or ChatGPT sign-in already running, or too many waiting | 429 | `rate_limited` |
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

Use an endpoint such as `ws://127.0.0.1:4180/v1/realtime`. Loopback is a private destination, so list it: `CALLHARBOR_AI_PRIVATE_NETWORKS=127.0.0.1/32`. Without that, validation shows **The endpoint resolves to a private address that this server does not allow.**

### Private network rules

- The variable is the outer bound. No UI or API can widen it.
- Use comma-separated IPv4 or IPv6 addresses or CIDR prefixes. Unset means none.
- IPv4 entries must be `/8` or narrower. IPv6 entries must be `/16` or narrower. Entries that cover all IPv4-mapped addresses are refused.
- Zone-scoped addresses, such as `fe80::1%eth0`, stop startup. Startup also stops on any entry that contains a translation prefix (NAT64 `64:ff9b::/96` and `64:ff9b:1::/48`, 6to4 `2002::/16`, or Teredo `2001::/32`). Those prefixes embed IPv4 addresses.
- Unspecified (`0.0.0.0`, `::`) and multicast addresses are always refused.
- A listed prefix allows only the addresses inside it. Listing `169.254.169.254/32` is the only way to reach a cloud metadata address, and the operator is responsible for that choice.
- List only the gateway host (for example `10.20.0.7/32`) or a narrow range that holds only your gateways. Do not list a range that also holds other services, databases or metadata endpoints. The allowlist applies to every owner it admits.
- The check runs on every call and every validation. A change takes effect on the next call.
- TLS to a private gateway over `wss://` uses the server's default system certificate roots. The gateway needs a certificate that a public CA issued for its host name. `ws://` is accepted only for loopback.
