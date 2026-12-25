# Administrator guide

This guide is for administrators of a CallHarbor installation. It describes the **Administration** area of the web app, one tab at a time. The REST routes behind each screen are in [api.md](api.md). Your own calls and settings are in the [user guide](user-guide.md).

Only an account with the administrator role sees **Administration** in the sidebar. Other users who open its address see a restricted message and no data.

## What an administrator can and cannot see

- In **Users** you see each account's username, role, status, sessions and connected apps.
- You can read a user's call content only by naming the user or the call, with a stated reason. Every read is recorded. See [Content access](#content-access).
- **Diagnostics** shows counts and states, never call content.

## Users

Open **Administration**, then **Users**. The table lists **All users** with the columns **Username**, **Role**, **Status**, **Sessions**, **Connected apps** and **Actions**.

### Create a user

1. In **Create user**, enter **Username** and **Initial password**.
2. Choose **Role**: **User** (the default) or **Administrator**.
3. Click **Create user**.

**Rules:**

- A username is 1 to 64 letters, numbers, dots, underscores or hyphens.
- A password is 12 to 1024 characters.
- If the installation allows sign-up through a sign-in provider, a first provider sign-in creates a separate account with no password. See [OpenID Connect sign-in](oidc.md#signup).

### Change a role

1. In the user's row, click **Make admin** or **Make user**.

**Expected result:** the notice "Role updated for {username}." appears.

### Deactivate or activate a user

1. In the user's row, click **Deactivate** or **Activate**.

**Expected result:** a deactivated user cannot sign in. Deactivation also ends that user's web sessions and connected apps. Reactivating does not restore them, so the user signs in and approves each client again.

**Restrictions for both actions:**

- On your own row, **Make admin**, **Make user**, **Deactivate** and **Activate** are disabled. The row says "You cannot change your own role or status. Another administrator must do it." The server also refuses to deactivate your own account. Ask another administrator.
- The installation must keep at least one active administrator. A change that would remove the last one, whether a role change or a deactivation, is refused: "At least one active administrator must remain."

### Reset a password

1. In the user's row, click **Reset password**.
2. Enter the new password in **New password for {username}**, then click **Save password**. Click **Cancel** to close the form.

**Expected result:** the notice "Password reset for {username}. Their sessions were revoked." appears.

A password is 12 to 1024 characters. A reset ends the user's web sessions and connected apps. A user cannot change their own password in the web app, so they must ask an administrator to reset it.

### Unlink a sign-in provider

1. In the user's row, click **Unlink SSO**. The button appears only for a user with a linked provider.

**Expected result:** the notice "Linked sign-in removed for {username}." appears.

**Restrictions:** the server refuses the unlink for a user with no password, and the row then shows "Something went wrong. Try again." Reset the user's password first, then unlink.

### Revoke sessions and app access

1. In the user's row, click **Revoke sessions and app access**.
2. In the confirmation, click **Revoke sessions and app access** again. To cancel, click **Keep access**.

**Expected result:** the notice "Revoked N sessions and M connected apps for {username}." appears, and the user's sessions stop working.

Use this to contain a suspected compromise without deactivating the account. Revoking sessions and app access, a password reset and deactivation do not end a call that is already connected. After a deactivation, a call still queued or starting can fail. To stop a connected call, see [Stopping a call](calls-telnyx.md#stopping-a-call). The call's owner or an administrator can stop it. The web app has no control for it.

Your own row has no **Revoke sessions and app access** button. Sign out instead.

## Policies

Open **Administration**, then **Policies**. This tab sets the call guardrails and the private-endpoint rules.

### Global call guardrails

**Global call guardrails** sets the defaults for all users.

1. Enter values in **Concurrent calls per user**, **Calls per user per hour**, **Longest call (seconds)**, **Cost limit per call**, **Allowed prefixes** and **Denied prefixes**.
2. Click **Save guardrails**.

**Expected result:** the notice "Global call guardrails saved." appears.

- Each prefix is in international format, such as `+1415`, one per line.
- The page shows "All users together can run at most N calls at once." The installation sets N.

### Per-user call policy

**User call policy** sets limits for one user.

1. Choose the user in **User**.
2. Change the fields you need under **Call policy for {username}**.
3. Click **Save user policy**. To drop every override for that user, click **Remove all overrides**.

**Expected result:** the notice "Call policy saved for {username}." appears. **Effective call policy** shows the limits that apply. After a removal, the notice reads "Overrides removed for {username}."

**Fields and limits.** These apply to both forms. The labels differ:

| Limit | Global form label | User form label | Accepted values |
| --- | --- | --- | --- |
| Concurrent calls | **Concurrent calls per user** | **Concurrent calls** | whole number, 1 to 1000 |
| Calls per hour | **Calls per user per hour** | **Calls per hour** | whole number, 1 to 10000 |
| Longest call | **Longest call (seconds)** | **Longest call (seconds)** | whole number of seconds, 30 to 7200 |
| Cost limit per call | **Cost limit per call** | **Cost limit per call** | amount above zero, up to 6 decimal places, such as `2.50` |

Zero cannot be saved. The server refuses a zero cost and a zero in each limit field. An empty field has no value at its level. In the global form, it falls back to the installation limit. In the user form, it shows **Inherit** and saving it removes that override, so the next layer applies.

### Call policy precedence

For each numeric limit, the value is the first of these that is set:

1. The user's override.
2. The global default.
3. The installation value.

The result is then capped by the installation value. A default or override looser than the installation cannot raise the limit above it. Cost follows the same rule.

Allow and deny lists combine differently:

- **Deny** is the union of the installation list, the global default and the user's list. A matching deny refuses the call, and no layer can remove another layer's deny.
- **Allow** has up to two groups. The installation allow list, if set, is one group. The second group is the user's allow list if it is not empty, otherwise the global default's allow list. A destination must match every group.

The hints on this tab describe the allow list incorrectly. The hint under **Allowed prefixes** says "The allow list applies only when the installation list is empty." The help text under **Call policy for {username}** says the allow list is "the installation list if set, otherwise this user's list, otherwise the global default." Both are wrong. The rule above is what is enforced.

Changes apply to the next call.

### Storage and retention

**Storage and retention** is read-only. It shows **Recordings by status** and the retention limits, with the note "Read-only. Set by the operator." Change them as described in [Retention](retention.md).

### Private AI endpoints

Private endpoints are the addresses in the installation setting `CALLHARBOR_AI_PRIVATE_NETWORKS`. The **Operator allowlist** section lists them.

Under **Who can use private AI endpoints**, choose one option and click **Save endpoint access**:

- **All users**: any user's AI profile can reach an address on the operator's allowlist.
- **Administrators only**: only administrator-owned profiles can reach those addresses. Other profiles are limited to public addresses.

A new installation starts with **Administrators only**. An installation that already had users when this setting was added keeps **All users**.

Switching to **Administrators only** asks you to confirm: **Switch to administrators only** or **Keep current setting**.

**Expected result:** the notice "Private endpoint access set to {option}." appears. The change applies to the next call or validation.

**Upgrade warning.** An installation upgraded from one with existing users keeps **All users**, so existing private gateways keep working. Before you switch to **Administrators only**, move any private gateway that users rely on to an administrator-owned profile. Then share that profile with them. See [Share an AI profile with users](#share-an-ai-profile-with-users).

## Sharing

Open **Administration**, then **Sharing**. This tab sets the installation default AI profile and shares your profiles with users.

### Installation default AI profile

1. Choose a profile in **Installation default AI profile**, or **No default**.
2. Click **Save default**.

**Expected result:** the notice "Installation default set to {name}." appears, or "Installation default cleared." for **No default**.

A user uses the default only if it is shared with them. Setting a default does not share it.

### Share an AI profile with users

1. In the profile's section, click **Share with users**.
2. Choose a user in **User to share with**.
3. Click **Share with user**.

**Expected result:** the notice "{name} is now shared with {username}." appears. The user sees the profile as read-only under **Shared with you** on their **AI profiles** page, with no actions.

The user's calls use your key, and so your provider account and its charges. The key is never shown to the user.

For how a grantee's calls use a shared AI profile, see [AI profiles](ai-profiles.md#sharing-an-ai-profile).

### Share a Telnyx profile with users

The **Your Telnyx profiles** section lists your Telnyx profiles, with the note "Keys are never shown here." Share one the same way as an AI profile. If you have none, the section says "You have no Telnyx profiles to share. Create one on AI profiles first."

The user's calls dial through your Telnyx profile, using your key, and so your Telnyx account. The key is used only for dialing and for hanging up, and it is never shown to the user. For details, see [Grants](calls-telnyx.md#grants).

### Stop sharing

1. Click **Stop sharing with {username}**. In the confirmation, click **Stop sharing**. To cancel, click **Keep sharing**.

The confirmation reads: "Stop sharing {name} with {username}? Their new calls will not use it. Calls already in progress are not affected."

**Expected result:** the notice "{name} is no longer shared with {username}." appears.

For an AI profile, access is checked again when the call's audio connects, so a call that is still starting can fail. For a Telnyx profile, access is checked when the call is dialed. A call that has already been dialed is not affected.

### Who can keep a share working

A shared profile works only while its owner is an active administrator. If you are demoted or deactivated, your shares stop working but are kept. They work again when you are an active administrator again.

ChatGPT-account profiles cannot be shared or used as the installation default. The page says so.

## Audit log

Open **Administration**, then **Audit log**. The log lists events, newest first.

1. Under **Filter events**, set **Actor** and **Target** (pick a user), **Action**, **Outcome**, **From** and **To**. **Action** takes an exact action name, such as `admin.content_access`.
2. Click **Apply filters**. To remove the filters, click **Clear filters**.
3. Click **Show details** on an event to see its detail. Click **Hide details** to close it.
4. Click **Load more events** for older events.

An actor can show as **System** or **Unknown user**.

To review administrator reads of call content, filter **Action** to `admin.content_access`. The administrator is in **Actor** and the owner is in **Target**. The reason is not a column. Open **Show details** to see it, with the resource.

Reading the log is not itself audited when it succeeds. A refused read by a non-administrator is recorded as `audit.read` with outcome `denied`. Audit retention is set by the installation. See [Retention](retention.md).

## Diagnostics

Open **Administration**, then **Diagnostics**. Click **Refresh diagnostics** to read the current state.

The top of the page shows four figures: **Active users**, **Calls in progress**, **Calls in the last 24 hours** and **Failed in the last 24 hours**. Below them are the panels **Version**, **Features**, **Users**, **Calls by status**, **Failures in the last 24 hours**, **Profile connectivity**, **Storage** and **Retention**.

The page says "Counts and states only. No call content, secrets or file paths are shown." You can therefore share the page when you ask for support.

In **Features**, **Outbound calls** shows **Enabled**, or "Disabled. Needs a public URL and the master key." when calls cannot be placed. The causes are:

- `CALLHARBOR_PUBLIC_URL` is not set. See [Configuration](configuration.md).
- The secrets master key is missing or not loaded. The server log then says "calls are disabled: they need the secrets master key." See [Secrets](secrets.md).

A refused diagnostics read is recorded in the audit log as a `denied` `diagnostics.read` row.

## Content access

Open **Administration**, then **Content access**. Use it for support and investigation.

1. Under **Open a user's calls**, choose a user in **User**.
2. Enter **Reason for access**. It must be 3 to 200 characters, with no control characters.
3. Click **View calls**.
4. In **Calls for {username}**, click a call to open it. Use **Status**, **Outcome** and **Search**, then **Apply filters**, to narrow the list. Click **Load more calls** for more, or **Change user** to choose another user.

The call page offers **Outcome**, **Transcript**, **Recording** with playback, and **Download recording**. Opening a call from **Calls for {username}** keeps the reason.

A reload or a directly opened address asks for the reason again, under **Enter a reason to open this call**. **Change user** also asks for it again.

**Rules:**

- **Nothing is browsed.** You name one user or one call. There is no list of content across users.
- **The reason is required**, and it is stored in the audit log. It is also sent with every read. CallHarbor's own request log does not record it, but a reverse proxy that logs full URLs may. Do not put sensitive data in a reason. Keep it to a short purpose, such as a ticket number.
- **Every read is recorded before it happens.** A read writes an `admin.content_access` row with the administrator, the owner, the resource and the reason. If that row cannot be written, the read fails and returns no content.
- **Refused reads are recorded too.** A non-administrator's refused read is recorded as `denied`. So is a read of a call or user that does not exist.
- **Playback writes two kinds of row.** Each audio request writes an `admin.content_access` row and a `recording.audio_read` row. To count reads, count only the `admin.content_access` rows. Each request counts as one read, not one listen.

For the routes behind this tab, see [Administrator content access](api.md#administrator-content-access).

## Related pages

- [User guide](user-guide.md): what your users see and do.
- [Retention](retention.md): what is deleted, when, and how to lower limits safely.
- [Configuration](configuration.md): installation settings, including the private-network list.
- [AI profiles](ai-profiles.md) and [Telnyx setup](calls-telnyx.md): integration setup.
- [OpenID Connect sign-in](oidc.md) and [Remote MCP (OAuth)](oauth-mcp.md): sign-in and client approval.
- [REST API](api.md): every route the screens above use.
