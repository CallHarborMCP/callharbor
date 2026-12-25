# Telnyx setup and calls

Use this guide to connect CallHarbor to Telnyx and place a first call. Do the
steps in order. Each step ends with what you should see. The internal detail is
in [calls-reference.md](calls-reference.md). The REST contract is in
[api.md](api.md#placing-calls), and the MCP tool is `make_call` in
`api/mcp/tools.json`.

## Before you start

You need:

- A running CallHarbor with a public `https` address, with the proxy forwarding
  WebSocket upgrades. See [docker.md](docker.md).
- `CALLHARBOR_PUBLIC_URL` set to that address, and the master key in place. See
  [configuration.md](configuration.md#server-and-public-access) and
  [secrets.md](secrets.md).
- A Telnyx account with a phone number that can place outbound calls.
- An administrator account on CallHarbor.

Without `CALLHARBOR_PUBLIC_URL` or the master key, calls are off. A call then
returns `503` with reason `calls_unavailable`, and the startup log says
`calls are disabled until CALLHARBOR_PUBLIC_URL is set`.

## 1. Create the Telnyx Call Control application

In the Telnyx portal:

1. Open **Voice > Programmable Voice**, then **Call Control / TeXML Applications**.
2. Choose **Create Voice App**, and enter a name.
3. Set **Use Webhook API version** to **API V2**.
4. Telnyx asks for a webhook URL. Enter your CallHarbor public address
   (`CALLHARBOR_PUBLIC_URL`). CallHarbor does not read this URL. It sends its own
   per-call callback URL with each dial.
5. Set **Call Cost Webhook Event** to **yes** if you want provider costs. Without
   it, calls show an estimate or no cost. See [Cost](calls-reference.md#cost).
6. Save the application. Copy its **Application ID**. CallHarbor needs it as the
   connection ID.

Expected result: the application is listed under **Call Control / TeXML
Applications**, with **Use Webhook API version** set to API V2. An application set
to V1 fails validation with `webhook_api_version_unsupported`.

Telnyx's documentation describes these fields in
[Configuring Call Control/TeXML Applications](https://support.telnyx.com/en/articles/4374050-configuring-call-control-texml-applications-voice-api).

## 2. Assign the number and check the add-ons

1. Open the phone number in the Telnyx portal and assign it to the Call Control
   application from step 1.
2. On the application, set **Outbound Voice Profile**.
   Telnyx needs an outbound voice profile on the application to place outbound
   calls. Choose one that is enabled for your account. This is a Telnyx setting. It
   is not the CallHarbor AI profile in step 6.
3. Keep Telnyx's add-ons off on the number and the application: call recording,
   transcription, answering-machine detection (AMD), AI assistants and cloud
   recording. CallHarbor does not enable them, and it records calls locally.

Expected result: the number's application is the one you created in step 1. The
number must be active. Validation checks both.

## 3. Create an API key and copy the webhook public key

1. Create a Telnyx API key with access to Call Control, using Telnyx's portal. The
   menu path for API keys is not confirmed in this guide, so follow Telnyx's
   current documentation. Copy the key now. CallHarbor stores it encrypted and
   never shows it again.
2. Open **Keys & Credentials**, then the **Public Key** tab. Copy the base64
   Ed25519 public key. This is the webhook public key.

Expected result: you have three values for step 4: the API key, the application ID
and the caller number in international format (for example `+15550001234`). You
also have the webhook public key.

## 4. Create a Telnyx profile in CallHarbor

Sign in as the user who will own the calls.

1. Open **AI profiles**. The **Telnyx profiles** section is below the AI profiles.
2. Choose **New Telnyx profile**.
3. Fill in the fields:

| Field | What to enter |
| --- | --- |
| **Name** | A label for the profile, at most 128 bytes. |
| **Caller number** | The number from step 2, in international format, such as `+15550001234`. |
| **Connection ID** | The Call Control application ID from step 1. Required. |
| **Telnyx API key** | The key from step 3. Required on create. |
| **Webhook public key** | The base64 Ed25519 key from step 3. |

4. Choose **Create profile**.

Expected result: the profile appears in **Telnyx profiles** with the status
**Not checked**. The API key is not shown again.

The form marks **Webhook public key** as optional. It is not optional for a call.
A profile without it is refused with `telephony_webhook_key_missing`. Enter the key
now.

## 5. Validate the profile

1. In **Telnyx profiles**, choose **Validate connection** on the profile.
2. Read the result.

Expected result: the status is **Verified** and a notice reads
"<name> is verified." Otherwise the status is **Failed**, and the profile shows the
reason as a message. Fix the setting it names, then validate again.

Validation checks the API key, the Call Control application (active, and with
webhook API version 2), and the caller number (active, and assigned to that
application). It sends only read requests to Telnyx, and it places no call.

Validation does **not** check the webhook public key. A **Verified** status does
not prove that Telnyx signs its webhooks with that key. The first call is the only
test of that. See [What is not yet verified](#what-is-not-yet-verified).

| Status reason | What to do |
| --- | --- |
| `invalid_credentials` | Telnyx refused the API key. Check the key, then validate again. |
| `application_not_found` | No Call Control application has this connection ID. Check the ID from step 1. |
| `application_inactive` | The application is inactive in Telnyx. Activate it there. |
| `webhook_api_version_unsupported` | Set **Use Webhook API version** to **API V2** in Telnyx, then validate again. |
| `number_not_found` | No owned number matches the caller number. Check the number. |
| `number_inactive` | The caller number is not active in Telnyx. |
| `number_not_on_application` | The number is not assigned to this application. Assign it in Telnyx (step 2). |
| `provider_unreachable` | Telnyx could not be reached or did not finish the check. Try again later. |
| `secrets_unavailable` | The server cannot read the stored keys. Check the master key. The page shows generic guidance for this code. |

Validation only changes the profile's status. A call still needs the profile to
be **Verified**, so validation has to pass before step 8.

## 6. Create an AI profile

A call also needs an AI profile. Create one in **AI profiles**, on the same page as
the Telnyx profiles, and choose its protocol explicitly.

If you have several AI profiles, mark one **Set as default**. A call uses the
default. With one profile and no default, a call uses that profile. With several
and no default, the call is refused with `ai_profile_ambiguous`. A user who owns
no AI profile can use one shared with them. See
[AI profile selection](ai-profiles.md#default-and-the-call-path).

Expected result: the AI profile is listed, and if you chose it as default it has
the **Default** badge.

## 7. Set the call limits

Installation limits come from the environment. See [Calls](configuration.md#calls)
in the configuration reference. Check these before the first call:

- `CALLHARBOR_MAX_CALL_DURATION_SECONDS` (default `7200`) is the longest call.
- `CALLHARBOR_RING_TIMEOUT_SECONDS` (default `30`) is how long Telnyx rings.
- `CALLHARBOR_CALL_ALLOW_PREFIXES` and `CALLHARBOR_CALL_DENY_PREFIXES` set which
  destinations may be called. Unset means any destination.
- `CALLHARBOR_MAX_CONCURRENT_CALLS` (default `10`) and
  `CALLHARBOR_USER_MAX_CONCURRENT_CALLS` (default `3`) cap simultaneous calls.
- `CALLHARBOR_USER_MAX_CALLS_PER_HOUR` (default `30`) caps calls per user per hour.

A cost limit (`CALLHARBOR_MAX_CALL_COST`) needs an estimate rate
(`CALLHARBOR_CALL_COST_ESTIMATE_PER_MINUTE`). Without the rate, a call with a cost
limit is refused with `cost_unavailable`. Read
[Cost](calls-reference.md#cost) before you set one.

Limits are read at startup. A change takes effect after a restart. Per-user limits
are set by an administrator. See [admin.md](admin.md#call-policy-precedence).

## 8. Place a first call

Use a number you own, and a destination you are allowed to call. A call is queued,
then dialed by the worker. Poll the call for progress.

### Through MCP (`make_call`)

The tool needs the `mcp:read` and `mcp:call` scopes. It takes these arguments:

| Argument | Required | Notes |
| --- | --- | --- |
| `profile_id` | yes | The Telnyx profile's ID from step 4. |
| `to` | yes | The destination, in E.164 form. |
| `objective` | yes | What the call is for. |
| `idempotency_key` | yes | A key you choose. The same key with the same request returns the same call. |
| `max_duration_seconds` | no | Between 1 and 7200. Omitted means 600, lowered to the policy maximum when that is smaller. |

It returns `call_id`, `status` `queued` and `created_at`. Then call `get_call` with
the `call_id`.

### Through REST

Sign in to get a session cookie and the CSRF token, then send the call:

```sh
curl -sS -c jar.txt -X POST https://callharbor.example.com/api/session \
  -H 'Content-Type: application/json' \
  -d '{"username":"you","password":"your-password"}'
```

The response body has `csrf_token`. Copy it, and send it on each write:

```sh
curl -sS -b jar.txt -X POST https://callharbor.example.com/api/v1/calls \
  -H 'Content-Type: application/json' \
  -H 'X-CSRF-Token: <csrf_token>' \
  -H 'Idempotency-Key: first-call-1' \
  -d '{"profile_id":"<profile id>","to":"+15550001234","objective":"Confirm the opening hours."}'
```

Expected result: `HTTP 202` with `{"call_id", "status": "queued", "created_at"}`.

Then check the call:

```sh
curl -sS -b jar.txt https://callharbor.example.com/api/v1/calls/<call_id>
```

The call moves from `queued` to `initiating`, `ringing`, `active`, `ending` and
`ended`. A successful call ends `ended` after the hangup webhook. A failed dial
ends `failed` with `outcome_reason_code` set. Use [Failures](#failures) to read
the reason.

Expected result on the phone: the destination rings from your caller number. The
AI then speaks the objective. The transcript is at
`GET /api/v1/calls/<call_id>/transcript`. This live behaviour is not yet verified
against Telnyx, so treat the first call as the test.

A `queued` result does not show that Telnyx dialed. Use the call's status to confirm
it.

## Refusals

A refused call writes no call row. The error code is one of the envelope codes,
and the message starts with a reason code, a colon and a short explanation.
Messages never contain full phone numbers or keys.

| Reason code | HTTP | Meaning and fix |
| --- | --- | --- |
| `calls_unavailable` | 503 | The worker is off. Set `CALLHARBOR_PUBLIC_URL` and the master key. |
| `telephony_not_verified` | 409 | The profile is not **Verified**. Validate it (step 5). |
| `telephony_connection_missing` | 409 | The profile has no connection ID. Edit it and add the ID. |
| `telephony_webhook_key_missing` | 409 | The profile has no webhook public key. Edit it and add the key. |
| `ai_profile_required` | 409 | The caller has no AI profile. Create one (step 6). |
| `ai_profile_ambiguous` | 409 | Several AI profiles and no default. Set a default (step 6). |
| `destination_denied` | 403 | The destination matches a deny prefix or the user's deny list. |
| `destination_not_allowed` | 403 | An allow list is set and the destination matches none of its prefixes. |
| `cost_limit_exceeded` | 403 | The estimate is above the per-call cost limit. |
| `max_duration_exceeds_policy` | 400 | An explicit `max_duration_seconds` is above the effective maximum. |
| `brief_too_large` | 400 | The brief is over `CALLHARBOR_MAX_CALL_BRIEF_BYTES`. Shorten the brief. |
| `cost_unavailable` | 409 | A cost limit is set but no estimate rate exists. |
| `concurrency_limit` | 409 | The user already has the maximum calls in progress. |
| `global_concurrency_limit` | 409 | The installation already has the maximum calls in progress. |
| `rate_limited` | 429 | The user has placed the maximum calls in the last hour. |
| `idempotency_conflict` | 409 | The key was used for a different request. Use a new key. |
| `idempotency_key_expired` | 409 | The key's call content was purged by retention. Use a new key. |
| `idempotency_key_required` | 400 | The `Idempotency-Key` header is missing. Send one. |

`brief_too_large` also appears for the AI profile's instructions, as
`brief_too_large: the session instructions exceed ...`.

An unknown or ungranted telephony profile returns `not_found` (404). Its message has
no reason code.

An omitted `max_duration_seconds` is not refused. The call uses 600 seconds, or the
effective maximum if that is lower. The bounds are in [Calls](configuration.md#calls).

## Failures

A call that is accepted (`202`) can still end without being answered. Read
`outcome_reason_code` on `GET /api/v1/calls/{call_id}`. These reasons come before
the call is answered:

| `outcome_reason_code` | Meaning | What to do |
| --- | --- | --- |
| `profile_unusable` | At dial time the profile was missing, not verified, had no connection ID or had no webhook key. | Fix the profile (step 4), validate it (step 5) and place a new call. |
| `policy_unavailable` | The worker had no call policy source, so it refused to dial. This should not happen in a normal install. | Keep the server log and report it. |
| `urls_unavailable` | The server cannot build the webhook or stream URL. | Check `CALLHARBOR_PUBLIC_URL`. |
| `plan_failed` | The dial could not be prepared, for example because a stored key could not be read. Nothing was sent to Telnyx. | Check the server log. Ask the administrator to check the master key. |
| `dial_rejected` | Telnyx answered with a 4xx error, so it refused the dial. | Read the server log line `dial rejected` for the status. Fix the profile, validate it, and place a new call. |
| `dial_unconfirmed` | The dial may or may not have reached Telnyx. The request timed out, failed in transit, got a 5xx, or the server stopped. A call that was dialing when the server stopped also gets this after a restart. | Check the Telnyx portal for a call from your number before you retry. Do not retry blindly. |
| `no_answer` | The phone rang for `CALLHARBOR_RING_TIMEOUT_SECONDS` and nobody answered. This timing is not yet checked against live Telnyx. | Expected if nobody answered. Try again later. |

Calls that were answered end with other reasons, such as `max_duration`,
`caller_silence` or `media_failed`. Their causes are in
[Ending a call from CallHarbor](calls-reference.md#ending-a-call-from-callharbor).

Under **Telnyx profiles**, a profile that was validated and then failed shows its
reason. The table in step 5 explains each.

## Grants

An administrator can share a Telnyx profile with a user. The grant lets the user
place calls through that profile. It does not show the owner's API key, and the
owner's key is used only for dialing and for hanging up.

1. Sign in as the administrator who owns the profile.
2. Open the admin **Sharing** area, and find **Your Telnyx profiles**.
3. Choose **Share with users** on the profile, pick the user, and choose
   **Share with user**.

Expected result: the user sees the profile under **Telnyx profiles** with the
badge **Shared by administrator**, and they cannot edit it. To remove access, choose
**Stop sharing** for that user in the same panel and confirm.

Only the owner, who must be an administrator, can grant or revoke. The grantee must
be an active user.

A grant does not give access to AI profiles. Share an AI profile separately. See
[AI profile selection](ai-profiles.md#default-and-the-call-path).

## What is not yet verified

No call has been placed to a live Telnyx account or a live AI provider while
writing this guide. The following are unverified:

- **The webhook public key is checked only on a call.** Validation does not check
  it. A call is the only check that Telnyx signs with that key.
- **Live call behaviour.** The callback, media stream, ringing, hangup and timing
  are tested only against in-process fakes. See
  [What is not yet verified](calls-reference.md#what-is-not-yet-verified) for the
  full list.
- **Cost delivery.** Provider costs appear only if Telnyx sends `call.cost` with
  the fields CallHarbor reads.
- **Telnyx portal labels.** The labels in steps 1 to 3 come from Telnyx's help
  article. Telnyx may rename them.
- **Cost and billing.** No price, invoice or entitlement has been checked.
