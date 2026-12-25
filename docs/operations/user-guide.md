# User guide

This guide is for people who use the CallHarbor web app to follow, review and manage their own calls. An administrator creates your account. If the installation allows sign-up through a sign-in provider, a first provider sign-in creates a separate account with no password. See [Sign in and out](#sign-in-and-out).

The web app does not place calls. Calls start from an MCP client or the REST API, using your account. You follow them in the web app.

## Where things are

The sidebar has these pages:

- **Dashboard**: totals and outcomes for your calls.
- **Calls**: your call history. Open a call to see its details.
- **AI profiles**: the AI settings calls use. The page also holds the **ChatGPT** connection and your **Telnyx profiles**. Setup is in [AI profiles](ai-profiles.md), [Telnyx setup](calls-telnyx.md) and [ChatGPT account sign-in](ai-profiles.md#chatgpt-account-sign-in-with-chatgpt). Profiles an administrator shares with you appear under **Shared with you**, read-only.
- **Connected apps**: the clients you approved to act for you.
- **Settings**: **Appearance**, **Recording and retention** and **Sign-in methods**. **Sign-in methods** is always listed. If the installation has no sign-in provider and your account is not linked to one, that page is empty.

## Start a call

The web app has no control that places a call. Start one from a client you trust. To connect an MCP client, follow [Remote MCP (OAuth)](oauth-mcp.md). To place a first call through the REST API, follow [Place a first call](calls-telnyx.md#8-place-a-first-call); REST uses your signed-in web session, not an app token.

A client can place calls only if you approved it with **Place and stop phone calls on your behalf**. Check its permissions in **Connected apps**.

## Follow your calls

1. Open **Calls**.
2. To find a call, type in **Search by recipient or number**, then click **Search**.
3. To narrow the list, choose a **Status** or an **Outcome**. Click **Clear filters** to remove them.
4. Click a call to open it. Click **Back to calls** to return to the list.

The table shows **Recipient**, **Started**, **Duration**, **Status**, **Outcome** and **Cost**. Click **Load more** for older calls. A call with no recipient shows "No recipient recorded".

**Restrictions:**

- The calls list, the dashboard and the call page do not refresh by themselves. Reload the page to see a call's new status, outcome or transcript.
- You see only your own calls. A call that belongs to another user shows "Call not found", the same as a call that does not exist.

### Status and outcome

- **Status** is the technical state of the call: Queued, Starting, Ringing, Active, Ending, Ended or Failed.
- **Outcome** is the task result: Success, Partial success, Failed, Unknown, or Pending assessment until a result is recorded.

The two measure different things. A call can be Ended and still have an outcome of Failed or Unknown.

On the **Dashboard**, the success rate is Success divided by the sum of Success, Partial success, Failed and Unknown. Pending calls are left out. The **Time window** control offers **Last 7 days** (the default), **Last 30 days** and **All time**. Totals count only your calls.

### Call details

The main column of a call shows **Outcome**, **Recording** and **Transcript**. The **More about this call** panel beside it holds **Brief**, **Timeline** and **Technical details**. All three are collapsed until you open them.

Each section loads on its own. If one fails, it shows its own message and a **Retry** button. The rest of the page still works.

### Transcript

- Each turn shows the speaker (Assistant, Recipient or System), its time and its text.
- A **Partial** badge marks a turn whose text is not final.
- When a recording can play, click a turn's time to seek the player to it.
- Click **Load more turns** for a long transcript.

While the call is still running, the transcript shows "Transcript in progress. Turns can still change until the call has finished." A call with no transcript shows "No transcript was recorded for this call."

### Recording playback

The **Recording** section shows one of these messages when there is no playable audio:

- "Recording was off for this call." No recording was made. See [Problems](#problems).
- "Recording in progress. It can be played once the call has finished."
- "No recording is available for this call."
- "No audio was saved for this call."

When audio exists, you can play it on the page. A **Partial recording** warning means parts of the call may be missing, or may differ from what was heard. To keep a copy, click **Download recording**.

**Restrictions:** you can play and download only your own recordings. Recordings are removed when their retention window passes.

## Recording and retention

### Turn recording on or off

1. Open **Settings**, then **Recording and retention**.
2. Switch **Record my calls** on.
3. In the dialog **Turn on call recording?**, click **Enable recording**.

**Expected result:** the badge reads **Recording on**, and the page shows "Call recording is on."

Before recording turns on, the dialog shows this text:

> Recording calls may require notifying or obtaining consent from the other party. Configure your AI call instructions to deliver any notice or request any consent required in your situation. You are responsible for compliance.

Giving notice and obtaining consent from the people you call is your responsibility. CallHarbor does not give legal advice.

To turn recording off, switch **Record my calls** off. The page shows "Call recording is off."

**What the setting affects:**

- A call is recorded only if the request that placed it asks for recording and your setting is on when the call is accepted. A client's request asks for recording only if it sets the `record` option, which is optional and off by default.
- Your setting is read again when the call's audio connects. Turning recording off before that prevents the recording. Turning it off after the audio has connected does not stop a call already in progress.
- Turning recording on does not record calls placed earlier.

### Set how long data is kept

1. Open **Settings**, then **Recording and retention**.
2. In **Retention**, enter **Recording retention (days)** and **Transcript retention (days)**.
3. Click **Save retention**.

**Expected result:** the page shows "Retention saved."

- Enter a whole number of days from 1 up to the maximum shown on the page. A value outside that range is refused.
- The page shows the effective value, which is the smaller of your value and the installation maximum.

**What is deleted:**

- A recording is deleted when its window passes, counted from when the recording was made. Changing the window applies to existing recordings too.
- A transcript window is counted from when the call ended. When it passes and a recording is still kept, the call stays in **Calls**, but its transcript, brief and timeline are removed.
- When the transcript window passes and no recording is kept, the whole call disappears from **Calls**.

**Shortening a window deletes data.** The page does not ask you to confirm a shorter window. Deletion happens on the next cleanup pass, and deleted data cannot be restored from CallHarbor. Backups made earlier keep the data until they are pruned. See [Retention](retention.md).

## Sign in and out

### Sign in with a password

1. On the page **Sign in to CallHarbor**, enter **Username** and **Password**.
2. Click **Sign in**.

**Expected result:** the **Dashboard** opens, and the sidebar shows "Signed in as {username} (user)" or "(administrator)".

If the installation has a sign-in provider, the page also shows **Continue with {provider}**. That button signs you in only to an account already linked to the provider, unless the installation allows sign-up. For an account that is not linked, the page shows "This identity is not linked to a CallHarbor account." For how an operator sets up a provider, see [OpenID Connect sign-in](oidc.md).

### Sign out

Click **Sign out**.

### Change your password

The web app has no control for changing your own password. Ask an administrator to reset it. A reset also ends your web sessions and connected apps, so you sign in again and approve each client again.

### Link or unlink a sign-in provider

1. Open **Settings**, then **Sign-in methods**.
2. To link a provider, click **Link {provider}**. Enter your current password in **Current password to link {provider}**, then click **Continue to {provider}**.
3. To remove the link, click **Unlink identity provider**.

**Expected result:** after an unlink, the page shows "Linked sign-in method removed."

Removing the link is refused if your account has no password: "Set a password before removing the linked sign-in, so you can still sign in to CallHarbor." Ask an administrator to reset your password first.

## Appearance

Open **Settings**, then **Appearance**.

- **Theme**: **System** follows your device's light or dark setting. **Light** and **Dark** do not.
- **Design preset**: Console or Harbor.
- **Accent color**: Blue, Teal, Violet or Green.
- **Density**: Comfortable or Compact.

Choices are saved to your account. If a save fails, the page shows no message. The new choice stays for the current page view, and the next load shows the saved value.

## Connected apps

Each approved client appears under **Connected apps** with its name (or "Unnamed app"), when it was last used, and its permissions:

- **View your calls, transcripts, recordings and profiles**
- **Place and stop phone calls on your behalf**

Any other permission is shown as "An unrecognised permission. Allow only if you expected it."

### Remove an app's access

1. Open **Connected apps**.
2. Click **Revoke access** for the app.
3. In the confirmation, click **Revoke access** again. To cancel, click **Keep access**.

**Expected result:** the page shows "Access for {app} was revoked. It can no longer call CallHarbor." The app leaves the list.

**Restrictions:**

- Revocation applies to the app's next request to CallHarbor.
- Revoking an app, ending your sessions, a password reset or deactivation does not end a call that is already connected. After a deactivation, a call still queued or starting can fail. To end a connected call, see [Stopping a call](calls-telnyx.md#stopping-a-call).
- To connect the app again, approve it again on the consent screen. See [Remote MCP (OAuth)](oauth-mcp.md#6-review-and-revoke-access).

## What you cannot do

| You want to | Do this |
| --- | --- |
| Start a call from the web app | Use an MCP client or the REST API. See [Start a call](#start-a-call). |
| End a call from the web app | Ask the client that placed it to end the call. See [Stopping a call](calls-telnyx.md#stopping-a-call). |
| Change your password | Ask an administrator to reset it. |
| Change your role or account status | Ask an administrator. |
| See another user's calls or recordings | Not possible here. An administrator can read one named call or user's calls, with a stated reason, and every read is recorded. |
| Change call limits | Ask an administrator. |

## Problems

| What you see | What to do |
| --- | --- |
| "Too many failed sign-in attempts. Wait 15 minutes and try again." | Wait 15 minutes, then sign in again. |
| "Invalid username or password." | Check the username and password. |
| "That password is not correct." | When linking a provider, enter your current password. |
| "Your session has ended. Sign in again." or "Your session ended. Sign in again." | Sign in again. |
| "This identity is not linked to a CallHarbor account." | Sign in with your password, then link the provider under **Settings**, **Sign-in methods**. |
| "This request has expired or was already answered. Return to the app and start again." | Start the connection again from your client. |
| "Call not found" | The call is not yours, or it does not exist. Check the link. |
| "Recording was off for this call." | No recording was made. Check that the client's request asked for recording and that **Record my calls** was on when the call was accepted. |
| "Recording in progress. It can be played once the call has finished." | Wait until the call ends. |
| A section shows its own error | Click **Retry** in that section. |
| "The server could not be reached. Check your connection and try again." | Check your connection, then try again. If it continues, tell your administrator. |
