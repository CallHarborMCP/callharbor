# User guide

This guide is for people who use the CallHarbor web app to follow, review and manage their own calls. An administrator creates your account.

The web app does not place calls. Calls start from an MCP client or the REST API, using your account. You then follow them in the web app.

## Where things are

The sidebar has these pages:

- **Dashboard**: totals and outcomes for your calls.
- **Calls**: your call history. Open a call to see its details.
- **AI profiles**: the AI settings that calls use. Setup is in [AI profiles](ai-profiles.md).
- **Connected apps**: the clients you approved to act for you.
- **Settings**: **Appearance**, **Recording and retention**, and **Sign-in methods**. The last appears only if your installation has a sign-in provider or your account is linked to one.

## Start a call

The web app has no control that places a call. Start one from a client you trust:

- To connect an MCP client, follow [Remote MCP (OAuth)](oauth-mcp.md). You approve the client once, on the consent screen.
- To place a first call through the REST API, follow [Place a first call](calls-telnyx.md#8-place-a-first-call).

A client can place calls only if you approved it with the call scope (`mcp:call`). Check the scopes in **Connected apps**.

## Follow your calls

1. Open **Calls**.
2. To find a call, type in **Search by recipient or number**, then click **Search**.
3. To narrow the list, choose a **Status** or an **Outcome**. Click **Clear filters** to remove them.
4. Click a call to open it. To return to the list, use the **Back to calls** link.

**Expected result:** the table shows **Recipient**, **Started**, **Duration**, **Status**, **Outcome** and **Cost**. Click **Load more** to see older calls. A call with no recipient shows "No recipient recorded".

**Restrictions:**

- You see only your own calls. A call that belongs to another user shows "Call not found", the same as a call that does not exist.
- **Dashboard** totals count only your calls. The **Time window** control offers **Last 7 days**, **Last 30 days** and **All time**.

### Status and outcome

- **Status** is the technical state of the call: Queued, Starting, Ringing, Active, Ending, Ended or Failed.
- **Outcome** is the task result: Success, Partial success, Failed, Unknown, or Pending assessment until a result is recorded.

The two measure different things. A call can be Ended and still have an outcome of Failed or Unknown. The **Dashboard** success rate counts only calls with an assessed outcome. Pending calls are not counted.

### Call details

A call page has these sections: **Brief**, **Outcome**, **Transcript**, **Recording**, **Timeline** and **Technical details**. Each section loads on its own. If one section fails, it shows its own message and a **Retry** button, and the rest of the page still works.

- **Outcome** gives the result, the reason for it, and the evidence behind it.
- **Timeline** lists what happened during the call, in order.
- **Technical details** holds the codes behind the result. They are collapsed by default.

### Transcript

- Each turn shows the speaker (Assistant, Recipient or System), its time, and its text.
- A **Partial** badge marks a turn whose text is not final.
- To play the recording from a turn, click its time. This works only when the call has a playable recording.
- Click **Load more turns** for a long transcript.

**Limits:**

- A transcript shows only what was captured. Some times are estimates, and some text may be truncated by the source. The page says so where it applies.
- A call with no transcript shows "No transcript was recorded for this call."
- Transcripts are removed when your transcript retention window passes. See [Recording and retention](#recording-and-retention).

### Recording playback

The **Recording** section shows one of these messages when there is no playable audio:

- "Recording was off for this call." The recording setting was off when the call was placed.
- "Recording in progress. It can be played once the call has finished."
- "No recording is available for this call."
- "No audio was saved for this call."

When audio exists, you can play it on the page. A **Partial recording** warning means parts of the call may be missing or may differ from what was heard.

To keep a copy, click **Download recording**. If your browser cannot play the recording, use the same link.

**Restrictions:** you can play and download only your own recordings. Recordings are removed when their retention window passes.

## Recording and retention

Recording is off until you turn it on.

### Turn recording on or off

1. Open **Settings**, then **Recording and retention**.
2. In **Call recording**, switch **Record my calls** on.
3. Read the dialog **Turn on call recording?** and click **Enable recording**.

**Expected result:** the badge reads **Recording on**, and the page shows "Call recording is on."

To turn recording off, switch **Record my calls** off. No dialog appears. The page shows "Call recording is off." Click **Cancel** in the dialog to keep recording off.

**What the setting affects:**

- A call is recorded only if the request that placed it asks for recording and your setting is on when the call is placed.
- A call placed while recording is off is not recorded, even if the request asks for it.
- If you turn recording off after a call was accepted, the call's recording flag is cleared once the call's media connects. The call is then not recorded.
- Turning recording on does not record calls placed earlier.

**Consent:** the dialog shows this text, which you must read before you turn recording on:

> Recording calls may require notifying or obtaining consent from the other party. Configure your AI call instructions to deliver any notice or request any consent required in your situation. You are responsible for compliance.

Setting up notices and consent for the people you call is your responsibility. CallHarbor does not give legal advice.

### Set how long data is kept

1. Open **Settings**, then **Recording and retention**.
2. In **Retention**, enter **Recording retention (days)** and **Transcript retention (days)**.
3. Click **Save retention**.

**Expected result:** the page shows "Retention saved."

**Rules:**

- Enter a whole number of days from 1 up to the maximum shown on the page. A value above the maximum is refused.
- The window that applies is the smaller of your value and the installation maximum.
- Retention settings never turn recording on or off.
- Audit retention is set by the installation, not by you.

**Shortening a window deletes data.** Recordings and transcripts older than the new window are deleted by the next cleanup pass. Deleted data cannot be restored from CallHarbor. A backup that an operator made earlier may still hold it until backup pruning removes it. See [Retention](retention.md).

## Sign in and out

### Sign in with a password

1. On the page **Sign in to CallHarbor**, enter **Username** and **Password**.
2. Click **Sign in**.

**Expected result:** the **Dashboard** opens. The sidebar shows "Signed in as {username} (user)" or "(administrator)".

If your account is linked to a provider, click **Continue with** the provider's name instead. The provider's sign-in returns to the home page. If you started from an approval link for a client, open that link again. For how an operator sets up a provider, see [OpenID Connect sign-in](oidc.md).

**Restrictions:**

- After repeated failed attempts, sign-in is blocked for a time: "Too many failed sign-in attempts. Wait 15 minutes and try again."
- If your session ends, the app shows "Your session has ended. Sign in again."

### Sign out

Click **Sign out** in the sidebar.

### Change your password

The web app has no control to change your own password. Ask an administrator to set a new one with **Reset password** in the **Users** tab. A reset also ends your web sessions and connected apps, so you sign in again and approve each client again.

### Link or unlink a sign-in provider

1. Open **Settings**, then **Sign-in methods**.
2. To link a provider, click **Link {provider name}**. Enter your password in the field labelled **Current password to link {provider name}**, then click **Continue to {provider name}**.
3. To remove the link, click **Unlink identity provider**.

**Expected result:** the page shows "Linked sign-in method removed." after an unlink.

**Restrictions:**

- You can link only with your current password, so an account that has no password cannot link.
- Removing a link is refused without a password. The message reads "Set a password before removing the linked sign-in, so you can still sign in to CallHarbor." You cannot set one yourself. Ask an administrator to reset your password first.

## Appearance

Open **Settings**, then **Appearance**.

- **Theme**: System, Light or Dark.
- **Design preset**: Console or Harbor.
- **Accent color**: Blue, Teal, Violet or Green.
- **Density**: Comfortable or Compact.

The choices are saved to your account and apply on every device you sign in on.

## Connected apps

Each approved client appears under **Connected apps** with its name (or "Unnamed app"), when it was last used, and its scopes. You can see which apps can place calls by their scopes.

### Remove an app's access

1. Open **Connected apps**.
2. Click **Revoke access** for the app.
3. In the confirmation, click **Revoke access** again. To cancel, click **Keep access**.

**Expected result:** the page shows "Access for {app} was revoked. It can no longer call CallHarbor." The app leaves the list.

**Restrictions:**

- Revocation applies to the next request the app makes.
- To connect the app again, approve it again on the consent screen. See [Remote MCP (OAuth)](oauth-mcp.md#6-review-and-revoke-access).
- Your administrator can also end your connected apps and web sessions. This happens when they deactivate your account or reset your password.

## What you cannot do

| You want to | Do this |
| --- | --- |
| Start a call from the web app | Start it from an MCP client or the REST API. See [Start a call](#start-a-call). |
| End a call from the web app | The web app has no control for this. End it through the client that placed it. The REST route is in [Ending calls](api.md#ending-calls). |
| Change your password | Ask an administrator to reset it. |
| Change your role or account status | Ask an administrator. You cannot change your own role or status. |
| See another user's calls or recordings | Not possible. An administrator can read one named call or user's calls with a stated reason, and every read is recorded. |
| Change call limits | Ask an administrator. Limits are set in **Policies**. |
| Remove a linked sign-in if you have no password | Ask an administrator to reset your password first, then unlink. |

## Problems

| What you see | What to do |
| --- | --- |
| "Too many failed sign-in attempts. Wait 15 minutes and try again." | Wait 15 minutes, then sign in again. |
| "Your session has ended. Sign in again." | Sign in again. |
| "Call not found" | The call is not yours, or it does not exist. Check the link. |
| "Recording was off for this call." | No recording was made for this call. Turn recording on before you place later calls. |
| "Recording in progress. It can be played once the call has finished." | Wait until the call ends. |
| "No audio was saved for this call." | No audio exists for this call. |
| "Your browser cannot play this recording. Use the download link instead." | Click **Download recording**. |
| "No transcript was recorded for this call." | The call has no transcript. |
| A section shows its own error | Click **Retry** in that section. |
| "The server could not be reached. Check your connection and try again." | Check your connection, then try again. If it continues, tell your administrator. |
| "Access for {app} was revoked." and the app is missing | Approve the app again if you want it back. |
| "Set a password before removing the linked sign-in, so you can still sign in to CallHarbor." | Ask an administrator to reset your password, then unlink. |
