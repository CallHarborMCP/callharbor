# ChatGPT manual verification

This procedure checks the ChatGPT account sign-in and a GPT-Live profile that uses it, on your own installation. Run it yourself, in order, and record what happens. No automated test in this repository uses a real ChatGPT account or makes a paid call, so this page does not state any result.

> **Live voice through a ChatGPT sign-in is unverified.** It may be blocked upstream (see [FEASIBILITY.md section 6](../protocol/FEASIBILITY.md#6-unresolved-upstream-ambiguities), item R23). A blocked result is a finding to record.

## Which ChatGPT account this is

This guide covers the ChatGPT account that CallHarbor uses as a **voice AI provider**. You sign in to it in **ChatGPT account** in the CallHarbor web UI, and an AI profile uses it for calls.

It is not the same as connecting ChatGPT as an MCP client. That is a different connection, for an AI assistant to call CallHarbor's tools. See [remote MCP (OAuth)](oauth-mcp.md). Do not use this guide to check MCP access, and do not use the MCP guide to check voice calls.

The rules for each step are in [AI profiles](ai-profiles.md). Read [ChatGPT account](ai-profiles.md#chatgpt-account-sign-in-with-chatgpt) before you start.

## Before you start

- A CallHarbor installation that you administer, with the master key configured. Without it, the server cannot store the sign-in. See [secrets.md](secrets.md).
- A browser session in the CallHarbor web UI.
- A ChatGPT account whose plan you are allowed to use for this test, and access to its settings.
- A notes file for the results. Do not record tokens, callback addresses, authorization URLs, email addresses or provider responses.
- For the optional call in step 6 only: a test number you own, and a **Verified** Telnyx profile with a connection ID and a webhook public key. See [Telnyx setup](calls-telnyx.md). **A call through CallHarbor can incur Telnyx and AI charges.** See step 6.

Steps use the web UI. Each step lists the expected text on the page. Where the page does not show a value, the step gives an API route to read it.

## 1. Connect the ChatGPT account

1. Open **ChatGPT account** in the web UI. Choose **Continue with ChatGPT**. If the status says the sign-in expired or did not grant plan usage, the button reads **Reconnect**.
2. On the ChatGPT page, sign in and approve access.
3. The browser opens `http://127.0.0.1:1455/auth/callback`. The page does not load. This is expected.
4. Copy the full address from the browser's address bar. Under **Finish sign-in**, paste it into **Callback address** and choose **Finish sign-in**.

Expected: the status reads **Connected.** A notice reads **Connected as** and your email, or **Connected.**

If the page shows **That sign-in could not be completed. Start again.**, start again from step 1. Each callback address works once, and any reply to it ends the attempt. A sign-in attempt is valid for 10 minutes.

Record: connected, or the message shown.

## 2. Check the status

1. Refresh the page. Read the status sentence under the **ChatGPT account** heading.
2. Read **Plan usage**. It shows a **Usage** link with "(opens ChatGPT in a new tab)". The page does not show a plan-usage flag.
3. To read the API values, open `/api/v1/chatgpt-connection` on your CallHarbor address in another tab of the same browser. You must be signed in.

Expected: the status sentence reads **Connected.** The API returns `status: "connected"` and `plan_usage_enabled: true`.

If the status sentence reads **Your ChatGPT sign-in did not grant plan usage. Reconnect and allow CallHarbor to use your ChatGPT plan.**, the sign-in did not grant plan usage. Reconnect, allow plan usage, and repeat this step.

Record: the status sentence, the API `plan_usage_enabled` value, and whether the **Account** line matches the account you signed in with. Do not record the email in shared notes.

## 3. Refresh the model list

1. In **AI profiles**, choose **New AI profile**, then choose **ChatGPT account** under **Credentials**.
2. Open the **Model** select. It loads the model list. Choose **Refresh models** to load it again.
3. To read the API response, open `/api/v1/chatgpt-connection/models` on your CallHarbor address in another tab of the same browser.

Expected: the **Model** select lists models, in ChatGPT's order. The API returns `200` with `models` and `voice_capability: "unverified"`.

A listed model is not proof that it supports voice. The list has no voice flag.

If the field shows one of these messages, stop and record it:

| Message | Meaning | What to do |
| --- | --- | --- |
| Connect your ChatGPT account to choose a model from its list. You can still enter a model ID. | Not connected | Go back to step 1 |
| Sign in with ChatGPT again to choose a model from its list. You can still enter a model ID. | The sign-in must be repeated | Go back to step 1 |
| ChatGPT could not be reached right now. Try again in a moment. | ChatGPT did not respond | Record it and try again later |

Cancel the new profile with **Cancel** when you finish this step. Step 4 creates it.

## 4. Create a ChatGPT account profile

1. Open **AI profiles** and choose **New AI profile**.
2. In **Name**, enter a name.
3. Under **Credentials**, choose **ChatGPT account**. The API key field is hidden. **Protocol** changes to **GPT-Live (WebSocket)** and is disabled.
4. Check **Endpoint URL**. When it is empty, it is filled with `wss://api.openai.com/v1/live/sessions`.
5. Choose a model from the list from step 3, or enter one by hand. Enter a voice. Model and voice are both required.
6. Choose **Create profile**.

Expected: the profile appears under **Your AI profiles** with the status **Not checked**.

If the save fails with **The AI profile is not valid. Check the fields and try again.**, check that the endpoint is the ChatGPT host, that the protocol is GPT-Live, and that no API key is set. Record the message. Do not retry the same input more than once.

Record: saved, or the message shown. Record whether the model was picked from the list or typed.

## 5. Validate the profile

1. Choose **Validate connection** on the profile. Wait while the button reads **Validating...**.
2. Read the notice and the badge.
3. To read the reason code, open `/api/v1/ai-profiles` on your CallHarbor address in another tab of the same browser. Find the profile by name and read `connectivity_reason`.

Validation opens a provider session and sends no audio. It does not place a call. See [Validation](ai-profiles.md#validation).

Expected: the notice reads `NAME is verified.` or `NAME could not be verified.` followed by the reason message. The badge reads **Verified** or **Failed**.

The reason message on the page is the one in this table. The API returns the code.

| Page message | API `connectivity_reason` | Meaning | Next step |
| --- | --- | --- | --- |
| `NAME is verified.` (badge **Verified**) | none | The provider accepted the session and echoed the same model and audio format | Step 6, if you choose to |
| The provider rejected the API key. | `auth_rejected` | The provider refused the sign-in token when opening the session | Record it. It may be an upstream limit |
| The provider rejected the session during startup. | `provider_rejected` | The provider sent an error during the startup handshake | Record it. It may be an upstream limit |
| Sign in with ChatGPT again. | `chatgpt_reauth_required` | The saved sign-in must be repeated | Go to step 1, then validate again |
| Connect your ChatGPT account first. | `chatgpt_not_connected` | No usable sign-in | Go to step 1 |
| The endpoint could not be reached. | `unreachable` | The endpoint could not be reached, or a token refresh failed temporarily | Try again later and record it |
| The endpoint did not finish the handshake in time. | `timeout` | The handshake did not finish in time | Record it and try again later |
| The endpoint did not accept a WebSocket connection. Check the URL. | `not_websocket` | The endpoint is not a live session | Record it. It is a finding about the endpoint |
| The endpoint speaks a different protocol from the one this profile selects. | `protocol_mismatch` | The endpoint is not a compatible live session | Record it. It is a finding about the endpoint |
| The endpoint cannot meet the audio requirements of this protocol. | `capability_mismatch` | The endpoint is not a compatible live session | Record it. It is a finding about the endpoint |

Record the reason code, and the badge. Do not copy provider text.

## 6. Optional: one short call

Do this step only when step 5 shows **Verified**. It is the only step that can cost money.

> **Warning.** This places a real call. Telnyx and AI provider charges may apply, and the call reaches a real phone number. Read [step 8 of the Telnyx guide](calls-telnyx.md#8-place-a-first-call) first, and use only a number you own.

1. Note the current default in **AI profiles**, so you can restore it later. Choose **Set as default** on the ChatGPT profile.
2. Place one call to your test number, as described in the Telnyx guide.
3. Say one short sentence, then hang up.
4. Open the call's page. Record whether the call was placed, whether the AI spoke, and the outcome shown.
5. Choose the previous default in **AI profiles**, then choose **Set as default**, to restore it.

If the AI side fails to connect, the call ends with `ai_dial_failed`. Open **Technical details** on the call page to see it. The call does not check the profile's status, so a call can reach this point even when step 5 did not show **Verified**.

Make only one call. A **Verified** result does not mean that a call works. A call that fails is a useful result to record.

## 7. Check the ChatGPT usage page

1. Open the usage or plan page for your account in ChatGPT's own settings, if your account has one.
2. Note whether any usage from the test appears there.

Record "appears", "does not appear" or "no such page". CallHarbor does not read usage data, so do not infer billing or entitlement from this page.

## 8. Check the access token's expiry

This checks how long the saved sign-in stays usable. CallHarbor reuses a stored access token until five minutes before it expires, so a validation in that time does not renew the sign-in. That is normal behavior.

1. Read `access_expires_at` from `/api/v1/chatgpt-connection`, as in step 2.
2. Record the time, and the time of your last validation.

Expected: `access_expires_at` shows a time while the status is `connected`. Near that time, CallHarbor refreshes the token itself on the next call or validation. You do not need to do anything for it.

CallHarbor does not show, and this procedure does not claim, how ChatGPT treats a sign-in after the CallHarbor app is removed from ChatGPT settings. Record what you observe if you test it. A validation that still shows **Verified** after the app was removed is a finding to record, not a CallHarbor defect.

## 9. Disconnect

1. In **ChatGPT account**, choose **Disconnect**, then in the confirmation choose **Disconnect ChatGPT**.
2. Read the message.
3. Validate the ChatGPT profile again.

Expected: the status reads **Disconnected. Sign in with ChatGPT to connect again.** The notice reads **Disconnected. ChatGPT-backed AI profiles can no longer make calls until you connect again.**

If the page instead shows **CallHarbor signed out, but ChatGPT did not confirm that the connection was removed. To finish, open ChatGPT Settings and disconnect CallHarbor there.**, the removal was not confirmed. Remove CallHarbor in ChatGPT's settings yourself.

Expected at sub-step 3: the page shows **Connect your ChatGPT account first.** (`chatgpt_not_connected`).

Record: the disconnect message shown, and the validation message from sub-step 3.

## Record your results

Write one line per step: the step number, the message or reason code, and the date. For example:

```text
step 2: status sentence "Connected.", plan_usage_enabled=true
step 3: 4 models listed, voice_capability=unverified
step 5: badge Failed, connectivity_reason=auth_rejected
step 9: notice "Disconnected. ChatGPT-backed AI profiles can no longer make calls until you connect again."
```

Do not record tokens, callback addresses, authorization URLs, provider responses, email addresses or call recordings.

## What counts as blocked

These results can happen in this preview. On their own, they do not show a CallHarbor defect:

- Validation shows **The provider rejected the API key.** (`auth_rejected`) or **The provider rejected the session during startup.** (`provider_rejected`), or a call fails with the same reasons.
- The ChatGPT account cannot use voice, and the provider says so.

Report these with the reason codes.

Report a defect only when a step that the docs describe as working does not behave as described.

## Not verified here

- Paste-back sign-in with CallHarbor on a remote server.
- Whether a listed model supports voice.
- Any billing, plan entitlement or price for ChatGPT or any provider.
- Any result from a real ChatGPT account. Only you can produce one, by running this procedure.
