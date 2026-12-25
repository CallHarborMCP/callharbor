# ChatGPT manual verification

This procedure checks the ChatGPT account sign-in and a `live_ws` voice profile that uses it, on your own installation. Run it yourself, in order, and record what happens. No automated test in this repository uses a real ChatGPT account or makes a paid call, so this page does not state any result.

> **Live voice through a ChatGPT sign-in is unverified.** It may be blocked upstream (see [FEASIBILITY.md section 6](../protocol/FEASIBILITY.md#6-unresolved-upstream-ambiguities), item R23). A blocked result is a finding to record. It is not a CallHarbor bug.

## Which ChatGPT account this is

This guide covers the ChatGPT account that CallHarbor uses as a **voice AI provider**. You sign in to it in **ChatGPT account** in the CallHarbor web UI, and an AI profile uses it for calls.

It is not the same as connecting ChatGPT as an MCP client. That is a different connection, for an AI assistant to call CallHarbor's tools. See [remote MCP (OAuth)](oauth-mcp.md). Do not use this guide to check MCP access, and do not use the MCP guide to check voice calls.

Read [ChatGPT account](ai-profiles.md#chatgpt-account-sign-in-with-chatgpt) before you start. The rules for each step are in [AI profiles](ai-profiles.md). This page does not repeat them.

## Before you start

- A CallHarbor installation that you administer, with the master key configured. Without it, the server cannot store the sign-in. See [secrets.md](secrets.md).
- A browser session in the CallHarbor web UI.
- A ChatGPT account whose plan you are allowed to use for this test, and access to its settings.
- A notes file for the results. Do not record tokens, callback addresses, authorization URLs, email addresses or provider response bodies.
- For the optional call in step 6 only: a test number you own. **A call through CallHarbor can incur Telnyx and AI charges.** See step 6.

The API calls below run from an authenticated browser session with the `X-CSRF-Token` header for changes. If you do not use the web UI, the routes are in [api.md](api.md#chatgpt-account).

## 1. Connect the ChatGPT account

1. Open **ChatGPT account** in the web UI. Choose **Continue with ChatGPT**. If the status says the sign-in expired or did not grant plan usage, the button reads **Reconnect**.
2. On the ChatGPT page, sign in and approve access.
3. The browser opens `http://127.0.0.1:1455/auth/callback`. The page does not load. This is expected.
4. Copy the full address from the browser's address bar. Paste it into **Callback address** and submit.

Expected: the status becomes **connected**.

If the result is "The pasted ChatGPT link is not valid for this sign-in", start again. A sign-in attempt is valid for 10 minutes and can be used once.

Record: connected, or the error message shown.

## 2. Check the status

1. Refresh the page. Read the status and the **Plan usage** line in **ChatGPT account**.
2. Equivalent API call: `GET /api/v1/chatgpt-connection`.

Expected: `status` is `connected` and `plan_usage_enabled` is `true`.

If `status` is `plan_usage_disabled`, the sign-in did not grant plan usage. Reconnect and allow plan usage, then repeat this step.

Record: `status`, `plan_usage_enabled`, and whether `email` matches the account you signed in with. Do not record the email in shared notes.

## 3. Refresh the model list

1. Choose **Refresh models**.
2. Equivalent API call: `GET /api/v1/chatgpt-connection/models`.

Expected: HTTP `200` with a list of model `id` values and `voice_capability: "unverified"`.

| HTTP status | Meaning | What to do |
| --- | --- | --- |
| `200` | The list was returned | Record the model count and `voice_capability` |
| `409` | Not connected, or the sign-in must be repeated | Go back to step 1 |
| `503` | ChatGPT could not be reached | Record it and try again later. Stop here until it is resolved |

A listed model is not proof that it supports voice.

## 4. Create a ChatGPT profile

1. Open **AI profiles** and choose **New AI profile**.
2. Enter a name.
3. Under **Credentials**, choose **ChatGPT account**. The API key field goes away, and the protocol switches to **GPT-Live (WebSocket)**.
4. Check **Endpoint URL**. When the field is empty, it is filled with `wss://api.openai.com/v1/live/sessions`.
5. Choose a model from the list from step 3, or choose **Enter a model ID manually** and type one. Enter a voice. Both are required.
6. Choose **Create profile**.

Expected: the profile is saved with the status **Not checked**.

If the save fails with "The server rejected the profile", check that the protocol is GPT-Live, that the endpoint host is the ChatGPT API host, and that no API key is set. Record the response. Do not retry the same input more than once.

Record: saved, or the error code. Record whether the model is `discovered` or `manual`.

## 5. Validate the profile

1. Choose **Validate connection** on the profile.
2. Equivalent API call: `POST /api/v1/ai-profiles/{profile_id}/validate`.
3. Record `connectivity_status` and `connectivity_reason`.

Validation opens a provider session and sends no audio. It does not place a call. See [Validation](ai-profiles.md#validation).

| Result | Meaning | Next step |
| --- | --- | --- |
| `verified` | The provider accepted the session and echoed the same model and audio format | Step 6, if you choose to |
| `auth_rejected` | The provider refused the token on the upgrade (HTTP 401 or 403) | Record it. It may be the upstream limit. Not a CallHarbor bug |
| `provider_rejected` | The provider sent an error during the startup handshake | Record it. It may be the upstream limit. Not a CallHarbor bug |
| `chatgpt_not_connected` | No usable sign-in | Repeat step 1 |
| `chatgpt_reauth_required` | The saved sign-in must be repeated | Go to step 8, then reconnect |
| `unreachable` | The endpoint could not be reached, or a token refresh failed temporarily | Try again later and record it |
| `timeout` | The handshake did not finish in time | Record it and try again later |
| `protocol_mismatch`, `capability_mismatch`, `not_websocket` | The endpoint is not a compatible live session | Record it. It is a finding about the endpoint |

Record the reason code and the HTTP status only. Do not copy provider text.

## 6. Optional: one short call

Do this step only when step 5 returned `verified`. It is the only step that can cost money.

> **Warning.** This places a real call. Telnyx and AI provider charges may apply, and the call reaches a real phone number. Read [step 8 of the Telnyx guide](calls-telnyx.md#8-place-a-first-call) first, and use only a number you own.

1. Make the ChatGPT profile the default in **AI profiles**, then place one call to your test number.
2. Say one short sentence, then hang up.
3. Record whether the call was placed, whether the AI spoke, and the call's final status.

Make only one call. A `verified` result does not mean that a call works. A call that fails is a useful result to record.

## 7. Check the ChatGPT usage page

1. Open the usage or plan page for your account in ChatGPT's own settings, if your account has one.
2. Note whether any usage from the test appears there.

Record "appears", "does not appear" or "no such page". CallHarbor does not read usage data, so do not infer billing or entitlement from this page.

## 8. Check how a removed sign-in is reported

This checks how CallHarbor reports a sign-in that ChatGPT no longer accepts.

1. In ChatGPT settings, remove CallHarbor from your connected apps.
2. In CallHarbor, validate the ChatGPT profile again.
3. Record the reason code.

Expected: `chatgpt_reauth_required` or `auth_rejected`.

If the result is `verified`, the saved token still works after the app was removed. Record it as a finding to report.

## 9. Disconnect

1. In **ChatGPT account**, choose **Disconnect**, then confirm.
2. Record `remote_revocation` from the result: `confirmed`, `unconfirmed` or `not_needed`.
3. If it is `unconfirmed`, remove CallHarbor from your ChatGPT settings yourself.
4. Validate the ChatGPT profile again.

Expected: `chatgpt_not_connected`.

## Record your results

Write one line per step: the step number, the HTTP status or reason code, and the date. For example:

```text
step 2: status=connected plan_usage_enabled=true
step 3: HTTP 200, 4 models, voice_capability=unverified
step 5: connectivity_reason=auth_rejected (HTTP 401 on upgrade)
step 9: remote_revocation=confirmed
```

Do not record tokens, callback addresses, authorization URLs, provider response bodies, email addresses or call recordings.

## What counts as blocked

These results are expected for this preview. They are not CallHarbor defects:

- Validation reports `auth_rejected` or `provider_rejected`, or a call fails with the same reasons.
- The ChatGPT account cannot use voice, and the provider says so.

Report these with the reason codes and HTTP statuses.

Report a defect only when a step that the docs describe as working does not behave as described.

## Not verified here

- Paste-back sign-in with CallHarbor on a remote server.
- Whether a listed model supports voice.
- Any billing, plan entitlement or price for ChatGPT or any provider.
- Any result from a real ChatGPT account. Only you can produce one, by running this procedure.
