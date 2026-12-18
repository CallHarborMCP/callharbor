# ChatGPT manual verification

This is a step-by-step check for the owner of a real installation. It tests the Sign in with ChatGPT connection and the `live_ws` voice path with a ChatGPT-backed profile. No automated test here uses a real ChatGPT account or makes a paid call, and this document does not claim any result. Its purpose is to record what happens on your installation.

Read [ChatGPT account](ai-profiles.md#chatgpt-account-sign-in-with-chatgpt) first. Live voice with a ChatGPT sign-in is **unverified**, and it may be blocked upstream (see [FEASIBILITY.md section 6](../protocol/FEASIBILITY.md#6-unresolved-upstream-ambiguities), item R23). A blocked result is a finding, not a CallHarbor bug.

## Before you start

- A running CallHarbor installation that you administer, with a browser session and CSRF token from the web UI.
- A ChatGPT account whose plan you are allowed to use for this test, and access to its settings page.
- A pen and paper or a notes file to record the reason codes and HTTP statuses. Do not record tokens, callback addresses or authorization URLs.
- A short test number you own, for the optional single call in step 6. Calls made through CallHarbor may incur Telnyx and AI charges. Stop after one short call.
- The master key is configured. Without it, the server refuses to store the sign-in (see [secrets.md](secrets.md)).

If the server is on a remote host, the sign-in still uses the paste-back flow. You do not need a browser on the server.

## 1. Connect the ChatGPT account

1. In the web UI, open the **ChatGPT account** section and choose **Continue with ChatGPT**. If the status says your sign-in has expired or did not grant plan usage, the button reads **Reconnect**.
2. On the ChatGPT page, sign in and approve access.
3. The browser opens `http://127.0.0.1:1455/auth/callback`, which does not load. This is expected.
4. Copy the full address from the browser's address bar and paste it into **Callback address**. Submit it.
5. Record the outcome: connected, or the error message shown. Note the status line.

If the error is "The pasted ChatGPT link is not valid for this sign-in", start again. The attempt expires after 10 minutes and can be used once.

## 2. Check the account status and email

1. Refresh the page, then read the status and the email shown under **ChatGPT account**.
2. Equivalent API call, from an authenticated browser session: `GET /api/v1/chatgpt-connection`.
3. Record `status`, `plan_usage_enabled` and whether `email` matches the account you signed in with. Do not record the email if you share the notes.

Expected: `status` is `connected` and `plan_usage_enabled` is `true`. If the status is `plan_usage_disabled`, the sign-in did not grant plan usage. Reconnect and approve plan usage, then repeat this step.

## 3. Refresh the models and record the list

1. Choose **Refresh models**.
2. Equivalent API call: `GET /api/v1/chatgpt-connection/models`.
3. Record the HTTP status. On `200`, record the list of `id` values and `voice_capability`.

On `409`, the owner is not connected or the sign-in must be repeated. On `503`, the provider could not be reached. Record which one and stop here until it is resolved.

A listed model is not proof of voice support. The response always says `voice_capability: "unverified"`.

## 4. Create a `chatgpt` live profile

1. In **AI profiles**, create a profile.
2. Set **Protocol** to `live_ws`.
3. Under **Credentials**, choose **ChatGPT account**. The API key field goes away, and the form switches the protocol to GPT-Live.
4. Check the **Endpoint URL**. It is pre-filled with `wss://api.openai.com/v1/live/sessions` when empty. The host must be the configured ChatGPT API host.
5. Choose one model from the list in step 3, or type one. Record whether it is `discovered` or `manual`.
6. Save.

Expected: the save succeeds. If it returns `400 invalid_input`, check the protocol, the endpoint host and that no API key is set. Record the status and do not keep retrying the same input.

## 5. Validate the profile and record the reason

1. Choose **Validate** on the profile.
2. Equivalent API call: `POST /api/v1/ai-profiles/{profile_id}/validate`.
3. Record the response's `connectivity_status` and `connectivity_reason`.

Expected reasons and what they mean:

| Result | Meaning | Next step |
| --- | --- | --- |
| `verified` | The handshake completed and echoed the same model and audio format | Go to step 6, if you choose to |
| `auth_rejected` | The provider refused the token on the upgrade (HTTP 401 or 403) | Record it. Expected if the upstream limit applies. Do not treat it as a CallHarbor bug |
| `provider_rejected` | The provider sent an error during the startup handshake | Record it. Expected if the upstream limit applies. Do not treat it as a CallHarbor bug |
| `chatgpt_not_connected` | No usable sign-in | Repeat step 1 |
| `chatgpt_reauth_required` | The saved sign-in must be repeated | Go to step 7, then reconnect |
| `unreachable` | The endpoint could not be reached, or a token refresh failed for a temporary reason | Try again later and record it |
| `timeout` | The handshake did not finish in time | Record it and try again later |
| `protocol_mismatch`, `capability_mismatch`, `not_websocket` | The endpoint is not a compatible live session | Record it. It is a finding about the endpoint |

Record the reason code and the HTTP status only. Do not copy any provider text.

## 6. Optional: one short call

Make this step only when step 5 returned `verified`. It is the only step that can cost money.

1. Place one call to your test number, with the ChatGPT profile as the default.
2. Say one short sentence, then hang up.
3. Record whether the call was placed, whether the AI spoke, and the call's final status.

Do not make more than one call in this test. A `verified` validation does not mean a call works, and a call that fails is a useful result to record.

## 7. Check the ChatGPT usage page

1. Open the ChatGPT usage page for your account, as shown in ChatGPT's own settings.
2. Note whether any usage from the test appears there.

Record what you see as "appears" or "does not appear". Do not infer billing or entitlement from the page alone, because CallHarbor does not read usage data.

## 8. Force a reauthorization

This checks how CallHarbor reports a sign-in that ChatGPT no longer accepts.

1. In ChatGPT Settings, remove the CallHarbor app from your connected apps.
2. In CallHarbor, validate the ChatGPT profile again.
3. Record the reason code.

Expected: `chatgpt_reauth_required` or `auth_rejected`. If you see `connected` without any problem, record it. That would mean the saved token still works after the app was removed, which is a finding to report.

## 9. Disconnect

1. In CallHarbor, choose **Disconnect** and confirm.
2. Record the `remote_revocation` value: `confirmed`, `unconfirmed` or `not_needed`.
3. If it is `unconfirmed`, confirm that CallHarbor is removed from ChatGPT Settings.
4. Validate the profile once more. Expected: `chatgpt_not_connected`.

## Record your results

Write one line per step: the step number, the HTTP status or reason code, and the date. The lines you record should look like this:

```text
step 2: status=connected plan_usage_enabled=true
step 3: HTTP 200, 4 models, voice_capability=unverified
step 5: connectivity_reason=auth_rejected (HTTP 401 on upgrade)
step 9: remote_revocation=confirmed
```

Do not record tokens, callback addresses, authorization URLs, provider response bodies, email addresses or call recordings in these notes.

## What counts as a blocked result

A blocked outcome is an expected result for this preview, not a CallHarbor defect, when:

- The validation reason is `auth_rejected` or `provider_rejected`, or the call setup fails with the same reasons.
- The ChatGPT account cannot use voice, and the provider says so.

Report it with the reason codes and HTTP statuses. Do not report it as a bug in the Sign in with ChatGPT flow unless a step that the docs describe as working does not behave as described.

## Self-hosted VM note

The official route is to sign in on a computer with a browser, then move the credentials to the VM. The VM then owns the refreshes. CallHarbor's paste-back sign-in completes on the server itself, using the installation's own host id. Host-specific usage attribution and revocation of ChatGPT plan access for transferred sessions are not yet available for CallHarbor. Do not rely on them until OpenAI documents them for your setup.
