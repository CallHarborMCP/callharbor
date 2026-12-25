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
- A CallHarbor user account. Any signed-in user can create a Telnyx profile and
  place calls. Sharing a profile with other users needs an administrator (see
  [Grants](#grants)).
- For the REST commands in step 8: bash, `curl`, `jq` and `openssl`.

Without `CALLHARBOR_PUBLIC_URL` or the master key, calls are off. A call then
returns `503` with reason `calls_unavailable`. The startup log says which one is missing:

- No public URL: `calls are disabled until CALLHARBOR_PUBLIC_URL is set`.
- No usable master key: `calls are disabled: they need the secrets master key`.

## 1. Create the Telnyx Call Control application

In the Telnyx portal:

1. In the Telnyx portal, open **Voice > Programmable Voice**, then the
   **Call Control / TeXML Applications** section.
2. Choose **Create Voice App**, and enter a name.
3. Set **Use Webhook API version** to **API V2**.
4. Telnyx asks for a webhook URL (**Send a webhook to the URL**). Enter your
   CallHarbor public address (`CALLHARBOR_PUBLIC_URL`, with `https`). CallHarbor does
   not read this URL. It sends its own per-call callback URL with each dial.
5. Set **Call Cost Webhook Event** to **yes** if you want provider costs. Without
   it, calls show an estimate or no cost. See [Cost](calls-reference.md#cost).
6. Save the application. Open its settings and copy the **Application ID**. CallHarbor
   needs it as the connection ID.

Expected result: the application is listed under **Call Control / TeXML
Applications**, with **Use Webhook API version** set to API V2. An application set
to V1 fails validation with `webhook_api_version_unsupported`.

Telnyx's documentation describes these fields in
[Configuring Call Control/TeXML Applications](https://support.telnyx.com/en/articles/4374050-configuring-call-control-texml-applications-voice-api).

## 2. Assign the number and check the add-ons

1. In the Telnyx portal, assign the phone number to the Call Control application
   from step 1. Telnyx's current documentation describes where to set this for your
   number type.
2. On the application, set **Outbound Voice Profile**. Telnyx's
   [application article](https://support.telnyx.com/en/articles/4374050-configuring-call-control-texml-applications-voice-api)
   says an application needs one to make outbound calls. Choose one that is enabled
   for your account. This is a Telnyx setting. It is not the CallHarbor AI profile
   in step 6.
3. Leave Telnyx's add-ons off for this application. CallHarbor's dial does not
   request call recording, transcription, answering-machine detection (AMD), AI
   assistants or deepfake detection. It records calls itself, when a call asks for
   it.

Expected result: the number's application is the one you created in step 1. The
number must be active. Validation checks both.

## 3. Create an API key and copy the webhook public key

1. Create a Telnyx API key in the Telnyx Mission Control Portal. Telnyx's
   [API key guide](https://developers.telnyx.com/docs/development/api-fundamentals/create-api-keys)
   describes the steps. Copy the key when Telnyx displays it. CallHarbor stores it
   encrypted and never shows it again.
2. In the Telnyx portal, open **Keys & Credentials**, then the **Public Key** tab.
   Copy the base64 Ed25519 public key. This is the webhook public key. Telnyx's
   [Update Webhook Sign Key Guide](https://support.telnyx.com/en/articles/8370064-update-webhook-sign-key-guide)
   gives the same location.

Expected result: you have three values for step 4: the API key, the application ID
and the caller number in international format (for example `+15550001234`). You
also have the webhook public key.

## 4. Create a Telnyx profile in CallHarbor

Sign in as the user who will own the profile. Any signed-in user can create one.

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

The web page does not show the profile's ID; step 8 shows how to look it up.

The profile shows `access` `owner` for your own profile, and `granted` for one
shared with you. Use either to place calls.

## 5. Validate the profile

1. In **Telnyx profiles**, choose **Validate connection** on the profile.
2. Read the result.

Expected result: the status is **Verified** and a notice reads
"*name* is verified." Otherwise the status is **Failed**, and the profile shows the
reason as a message. Fix the setting it names, then validate again.

Validation checks the API key, the Call Control application (active, and with
webhook API version 2), and the caller number (active, and assigned to that
application). It sends only read requests to Telnyx, and it places no call.

A **Verified** status does **not** prove:

- **The webhook public key.** Validation never reads it. Only a call shows that
  the key matches the key Telnyx signs with.
- **Public reachability of CallHarbor.** Validation runs on the server. It does not
  test that Telnyx can reach `CALLHARBOR_PUBLIC_URL`.
- **The WebSocket upgrade through your proxy.** Call media uses a WebSocket. The
  proxy must forward upgrades. Validation does not test this.
- **Audio.** Validation places no call and streams no audio.
- **The AI provider.** The AI profile has its own check. Validation of the Telnyx
  profile does not touch it.
- **Account balance and outbound permission.** Validation does not check the
  account's balance, credit or whether Telnyx lets this account dial the
  destination.

The first call is the test for these. See
[What is not yet verified](#what-is-not-yet-verified).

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

> **Warning: this places a real call, on both MCP and REST.** Telnyx may charge for
> the call, and the AI provider may charge for the session. Call a number you own,
> such as your own mobile. The examples use `+15550009876`. Replace it with your own
> number before you run a command. Do not call a number that is not yours.

A call is queued, then dialed by the worker. The steps below start the call, poll it,
stop it and read the result. Nothing here has been run against live Telnyx. See
[What is not yet verified](#what-is-not-yet-verified).

### Through MCP (`make_call`)

The tool needs the `mcp:read` and `mcp:call` scopes. It takes these arguments:

| Argument | Required | Notes |
| --- | --- | --- |
| `profile_id` | yes | The Telnyx profile's `id`. Get it from `get_profiles` (step 4). |
| `to` | yes | The destination, in E.164 form, such as `+15550009876`. Use your own number. |
| `objective` | yes | What the call is for. |
| `idempotency_key` | yes | A key you generate. See [Retrying safely](#retrying-safely). |
| `max_duration_seconds` | no | Between 1 and 7200. Omitted means 600, lowered to the policy maximum when that is smaller. For a first call, use a short value such as `120`. |

It returns `call_id`, `status` `queued` and `created_at`. Then call `get_call` with
the `call_id`, and read the status as described in [Polling](#polling-the-call).

### Through REST

Run these commands in one bash session. They need `curl`, `jq` and `openssl`. Set the base URL and the destination
first. Replace the example values with yours. The work files go in one `mktemp`
directory, which the clean-up step removes.

```sh
BASE_URL='https://callharbor.example.com'
DEST='+15550009876'   # your own number
WORK=$(mktemp -d)
JAR="$WORK/jar"
```

Sign in. The password prompt does not echo. The password reaches `jq` and `curl` only
through pipes, so it is not in the process list:

```sh
read -rp "CallHarbor username: " USERNAME
read -rsp "CallHarbor password: " PASSWORD; echo
LOGIN_STATUS=$(printf '%s' "$PASSWORD" | jq -Rs --arg u "$USERNAME" '{username:$u, password:.}' \
  | curl -sS -c "$JAR" -X POST "$BASE_URL/api/session" \
      -H 'Content-Type: application/json' --data @- \
      -o "$WORK/login.json" -w '%{http_code}')
unset PASSWORD
echo "sign-in HTTP $LOGIN_STATUS"
if [ "$LOGIN_STATUS" != 200 ]; then cat "$WORK/login.json"; echo; fi
CSRF_TOKEN=$(jq -r '.csrf_token // empty' "$WORK/login.json")
```

Expected result: `sign-in HTTP 200`, and `CSRF_TOKEN` is set. Any other status prints
the error body. `401` with `invalid_credentials` means the username or password is
wrong. `429` with `throttled` means too many attempts; wait 15 minutes before you
try again.

Find the profile's ID. The response is `{"telephony_profiles": [...]}`. It is not
paginated, so every profile is in one response:

```sh
curl -sS -b "$JAR" "$BASE_URL/api/v1/telephony-profiles" -o "$WORK/profiles.json" \
  -w 'profiles HTTP %{http_code}\n'
jq '.telephony_profiles[] | {id, name, connectivity_status}' "$WORK/profiles.json"
```

Expected result: `profiles HTTP 200`, and one object for each profile you can use.
Copy the `id` of the profile from step 4 into `PROFILE_ID`. Its `connectivity_status`
must be `verified`. Otherwise the call is refused with `409` and
`telephony_not_verified`.

```sh
PROFILE_ID='<id of your profile from the list>'
```

MCP's `get_profiles` returns the same `id` values.

Send the call. The body is kept in `BODY`, so a retry sends the same bytes. The
`max_duration_seconds` of `120` caps this test call at two minutes. The key is generated
once, and `openssl` makes 32 hex characters, which is within the 128-character limit:

```sh
IDEM_KEY=$(openssl rand -hex 16)
BODY=$(jq -n --arg p "$PROFILE_ID" --arg to "$DEST" \
  '{profile_id:$p, to:$to, objective:"This is a test call from CallHarbor. Greet the person and say that this is a test.", max_duration_seconds:120}')
printf '%s' "$BODY" | curl -sS -b "$JAR" -X POST "$BASE_URL/api/v1/calls" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF_TOKEN" \
  -H "Idempotency-Key: $IDEM_KEY" \
  -o "$WORK/call.json" -w 'create call HTTP %{http_code}\n' --data @-
cat "$WORK/call.json"; echo
CALL_ID=$(jq -r '.call_id // empty' "$WORK/call.json")
```

Expected result: `create call HTTP 202`, and the body has `call_id`, `status` `queued`
and `created_at`. `CALL_ID` is set from the response. If the status is not `202`, the
body above is the error. Its `error.code` and reason are listed in
[Refusals](#refusals).

#### Retrying safely

Use the same `Idempotency-Key` to retry after a timeout or a lost response. The server
returns the call you already placed, and it does not dial again. Send the same `$BODY`
with the same `$IDEM_KEY`:

```sh
printf '%s' "$BODY" | curl -sS -b "$JAR" -X POST "$BASE_URL/api/v1/calls" \
  -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF_TOKEN" \
  -H "Idempotency-Key: $IDEM_KEY" -o "$WORK/replay.json" -w 'replay HTTP %{http_code}\n' --data @-
jq -r '.call_id' "$WORK/replay.json"
```

Expected result: `replay HTTP 202`, and the same `call_id` as before.

For a new call, generate a new key with `IDEM_KEY=$(openssl rand -hex 16)`. Reusing a
key with a different body returns `409` with `idempotency_conflict`.

#### Polling the call

```sh
curl -sS -b "$JAR" "$BASE_URL/api/v1/calls/$CALL_ID" -o "$WORK/call-view.json" \
  -w 'poll HTTP %{http_code}\n'
jq '{technical_status, task_outcome, outcome_reason_code: .details.outcome_reason_code, answered_at, ended_at}' "$WORK/call-view.json"
```

Expected result: `poll HTTP 200`. Poll again every few seconds until `technical_status`
is `ended` or `failed`. The progress field is `technical_status`. Its values are:

| `technical_status` | What it means |
| --- | --- |
| `queued` | CallHarbor accepted the call. The worker has not dialed yet. |
| `initiating` | The worker is dialing. |
| `ringing` | CallHarbor marks the call `ringing` when Telnyx sends `call.initiated`. |
| `active` | The destination answered, and the call is live. |
| `ending` | CallHarbor or Telnyx is ending the call. |
| `ended` | The call finished. |
| `failed` | The call did not connect, or setup failed. `outcome_reason_code` says why. |

Not every call goes through every state. A call that is not answered goes from
`ringing` to `failed`, whatever the hangup reason. It never reaches `active`. When the
other side hangs up an answered call, it goes from `active` to `ended`. When CallHarbor
ends the call, it goes to `ending` first, and then to `ended`. Check
`details.outcome_reason_code` on a `failed` or `ended` call. For the codes, see
[Failures](#failures).

Expected result on the phone: the destination rings from your caller number. Answer
it and say hello. CallHarbor gives the AI the objective as an instruction and does not
ask it to speak first, so it may stay silent until you speak. Hang up when you have
heard a reply. The AI cannot hang up the call itself.

#### Stopping a call

Use this to end the call early, or as the emergency stop:

```sh
curl -sS -b "$JAR" -X POST "$BASE_URL/api/v1/calls/$CALL_ID/hangup" \
  -H "X-CSRF-Token: $CSRF_TOKEN" -o "$WORK/hangup.json" -w 'hangup HTTP %{http_code}\n'
cat "$WORK/hangup.json"; echo
```

Expected result: `hangup HTTP 200`, with `call_id`, `technical_status` and
`task_outcome`. The response shows that CallHarbor accepted the request and recorded
the change. It does not show that Telnyx has ended the leg, so poll the call to
confirm. The status stays `ending` until Telnyx confirms the hangup. Without that
confirmation, CallHarbor keeps checking the call and sends the hangup again. The owner or an administrator can hang up a call. Other users get `404`
`not_found`.

In MCP, call `hangup_call` with the `call_id`. The web UI has no hang-up control.
For the emergency case, see
[Emergency hangup](calls-reference.md#emergency-hangup).

#### Reading the result

When the call has ended, read its outcome, transcript and recording:

| What | Web UI | REST | MCP |
| --- | --- | --- | --- |
| Outcome and status | **Calls**, then the call (**Outcome** panel) | `GET /api/v1/calls/$CALL_ID` | `get_call` |
| Transcript | The call page (**Transcript** panel) | `GET /api/v1/calls/$CALL_ID/transcript`, with `cursor` for more pages | `get_transcript` |
| Recording | The call page (**Recording** panel) | `GET /api/v1/calls/$CALL_ID/recording` (metadata), `/recording/audio` (WAV) | `get_recording` (metadata; audio at `download_path`) |
| Event timeline | The call page (**Events** timeline) | `GET /api/v1/calls/$CALL_ID/events` | Not in the MCP tools |

The recording panel says "Recording was off for this call" when the call did not
request a recording. A call records only when its owner has turned on recording. When
there is no recording, the metadata endpoint returns `404` with `not_found`. While a
call is in progress, the panel says the recording can be played once the call has
finished, and the audio endpoint returns `409` until then.

#### Clean up

Sign out, then remove the work directory and the variables:

```sh
curl -sS -b "$JAR" -X DELETE "$BASE_URL/api/session" \
  -H "X-CSRF-Token: $CSRF_TOKEN" -o /dev/null -w 'sign-out HTTP %{http_code}\n'
rm -rf "$WORK"
unset USERNAME PASSWORD CSRF_TOKEN IDEM_KEY BODY JAR WORK LOGIN_STATUS PROFILE_ID DEST BASE_URL CALL_ID
```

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
`details.outcome_reason_code` on `GET /api/v1/calls/{call_id}`. The first group of
reasons comes before the call is answered:

| `outcome_reason_code` | Meaning | What to do |
| --- | --- | --- |
| `profile_unusable` | At dial time the profile was missing, not verified, had no connection ID or had no webhook key. | Fix the profile (step 4), validate it (step 5) and place a new call. |
| `policy_unavailable` | The worker had no call policy source, so it refused to dial. This should not happen in a normal install. | Keep the server log and report it. |
| `urls_unavailable` | The server cannot build the webhook or stream URL. | Check `CALLHARBOR_PUBLIC_URL`. |
| `plan_failed` | The dial could not be prepared, for example because a stored key could not be read. Nothing was sent to Telnyx. | Check the server log. Ask the administrator to check the master key. |
| `dial_rejected` | Telnyx answered with a 4xx error, so it refused the dial. | Read the server log line `dial rejected` for the status. Fix the profile, validate it, and place a new call. |
| `dial_unconfirmed` | The dial may or may not have reached Telnyx. The request timed out, failed in transit, got a 5xx, or the server stopped. A call that was dialing when the server stopped also gets this after a restart. | Check the Telnyx portal for a call from your number before you retry. Do not retry blindly. |
| `no_answer` | The phone rang for `CALLHARBOR_RING_TIMEOUT_SECONDS` and nobody answered. | Expected if nobody answered. Try again later. |
| `busy`, `rejected` | The line was busy, or the call was refused. | Try again later, or check the destination. |
| `ai_dial_failed` | The call was answered, but CallHarbor could not open the AI session. The AI profile's connection or key failed. | Check the server log for the AI profile error. Fix the AI profile (step 6) and place a new call. |
| `capability_mismatch` | The AI profile's protocol does not support the call's audio format or two-party transcript. | Choose a protocol the server supports for the AI profile (step 6). |
| `media_failed` | The call was answered, and the media stream ended with an error. One possible cause is a proxy that does not forward WebSocket upgrades. | Check the proxy forwards WebSocket upgrades to `/telnyx/calls/`, and that `CALLHARBOR_PUBLIC_URL` is reachable from the internet. |
| `caller_silence` | The call was answered, then neither side was heard for 30 seconds. | Speak first when you answer. If you did and heard nothing back, check the AI profile and the server log. |
| `reconcile_timeout`, `reconcile_expired`, `restart_reconciled` | CallHarbor closed the call itself: Telnyx's webhooks did not arrive, hangup retries ran out, or the server restarted during the call. | For `reconcile_timeout`, check the [webhook key](#webhooks-rejected-for-a-wrong-public-key) and that Telnyx can reach `CALLHARBOR_PUBLIC_URL`. For the others, see [Restart reconciliation](calls-reference.md#restart-reconciliation). |

The `ai_dial_failed` and `capability_mismatch` rows happen after answer, when the
media stream starts and CallHarbor opens the AI session. The `max_duration`,
`voicemail_reported` and other end reasons are covered in
[Ending a call from CallHarbor](calls-reference.md#ending-a-call-from-callharbor).

### Webhooks rejected for a wrong public key

Telnyx signs each webhook with its private key. The public key on the profile is the
one that verifies that signature. If it is not the key Telnyx signed with, CallHarbor
refuses the webhook with `401` and changes nothing. A refused webhook does not change
the call.

What you see:

- **CallHarbor's server log** has an `http request` line for the webhook route with
  `status` `401`. The line does not give the reason. The `webhook event rejected` line
  is written only after the signature passes, so it does not appear for this refusal.
- **The call** stays `initiating`, because the `call.initiated` event that moves it to
  `ringing` is refused. After the ring timeout and a grace period, CallHarbor moves
  the call to `ending` with `reconcile_timeout`, and logs `overdue call ended`. Read the reason in
  `details.outcome_reason_code`.

To fix it, copy the public key again from **Keys & Credentials > Public Key** in
Telnyx, edit the profile, save, and validate. Then place a new call. Validation does
not check the key, so a successful validation does not confirm the fix.

A webhook with a valid signature but an event that does not match the call is logged
as `webhook event rejected`. That line is written only after the signature passes.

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

The commands in this guide have not been run against a live Telnyx account or a live
AI provider. The following are unverified:

- **The webhook public key is checked only on a call.** Validation does not check
  it. Only a call shows whether the public key verifies Telnyx's signatures.
- **Live call behaviour.** The callback, media stream, ringing, hangup and timing
  are tested only against simulated Telnyx and AI services. See
  [What is not yet verified](calls-reference.md#what-is-not-yet-verified) for the
  full list.
- **Cost delivery.** Provider costs appear only if Telnyx sends `call.cost` with
  the fields CallHarbor reads.
- **Telnyx portal labels.** The labels for the application settings in step 1 come
  from Telnyx's [application article](https://support.telnyx.com/en/articles/4374050-configuring-call-control-texml-applications-voice-api).
  The menu path for API keys and phone numbers is not in that article. Telnyx may
  rename either.
- **Cost and billing.** No price, invoice or entitlement has been checked.
