# Administrator guide

This guide is for administrators of a CallHarbor installation. It describes the **Administration** area of the web app, one tab at a time. The REST routes behind each screen are listed in [api.md](api.md). Your own calls and settings are in the [user guide](user-guide.md).

Only an account with the administrator role sees **Administration** in the sidebar. Other users who open its address see a restricted message and no data.

## What an administrator can and cannot see

- You can see every user's account facts: username, role, status, session count and connected-app count.
- You can read a user's call content only by naming the user or the call, with a stated reason. Every read is recorded. See [Content access](#content-access).
- You cannot browse all calls or recordings together. Diagnostics shows counts and states, never content.
- An AI profile's API key is never returned to a grantee, and it is not shown in the sharing list.
- You cannot end your own session from **Users**. Sign out instead, or ask another administrator.

## Users

Open **Administration**, then **Users**. The table lists **All users** with the columns **Username**, **Role**, **Status**, **Sessions**, **Connected apps** and **Actions**.

### Create a user

1. Enter **Username** and **Initial password** in **Create user**.
2. Choose **Role**: **User** or **Administrator**.
3. Click **Create user**.

**Expected result:** the new user appears in the table.

### Change a role

1. In the user's row, click **Make admin** or **Make user**.

**Expected result:** the notice "Role updated for {username}." appears.

**Restrictions:**

- Your own row has no role or status controls. The row says "You cannot change your own role or status. Another administrator must do it." The server refuses to deactivate your own account. It does not refuse a role change on your own account, so the rule relies on the screen. Ask another administrator to change your role.
- The installation must keep at least one active administrator. A change that would remove the last one is refused: "At least one active administrator must remain."

### Deactivate or activate a user

1. In the user's row, click **Deactivate** or **Activate**.

**Expected result:** a deactivated user cannot sign in. Deactivating also ends that user's web sessions and connected apps. Reactivating does not restore them, so the user signs in again and approves clients again.

**Restrictions:** the server refuses to deactivate your own account. The last active administrator cannot be deactivated.

### Reset a password

1. In the user's row, click **Reset password**.
2. Enter the new password in the field labelled **New password for {username}**, then click **Save password**. Click **Cancel** to close the form without a change.

**Expected result:** the notice "Password reset for {username}. Their sessions were revoked." appears.

**Effects:** a password reset ends the user's web sessions and connected apps. The user must sign in with the new password and approve each client again.

The web app has no screen where a user changes their own password, so a reset is the way to change it. An administrator who resets their own password loses their own sessions and connected apps too.

### Unlink a sign-in provider

1. In the user's row, click **Unlink SSO**. The button appears only for a user with a linked provider.

**Expected result:** the notice "Linked sign-in removed for {username}." appears. The user keeps their password and can still sign in with it.

### Revoke sessions and app access

1. In the user's row, click **Revoke sessions and app access**.
2. In the confirmation, click **Revoke sessions and app access** again. To cancel, click **Keep access**.

**Expected result:** the notice "Revoked N sessions and M connected apps for {username}." appears. The user's existing session stops working at once.

**Use this to contain a suspected compromise without deactivating the account.** To stop a user from signing in at all, deactivate the account instead. Deactivation also ends sessions.

**Restriction:** the button does not appear on your own row. Sign out instead.

The **Sessions** and **Connected apps** columns show what a revocation would end.

## Policies

Open **Administration**, then **Policies**. This tab sets the call guardrails and the private-endpoint rules.

### Global call guardrails

**Global call guardrails** sets the default limits for all users.

1. Enter values in **Concurrent calls per user**, **Calls per user per hour**, **Longest call (seconds)**, **Cost limit per call** (with the installation currency), **Allowed prefixes** and **Denied prefixes**.
2. Click **Save guardrails**.

**Expected result:** the new defaults apply to the next call. No restart is needed.

**Limits:**

- The installation's own values cap these defaults. A default looser than the installation does not raise the limit above it.
- The page shows "All users together can run at most N calls at once." That total is set by the installation.
- Prefixes must be E.164 prefixes such as `+1415`.

### Per-user call policy

**User call policy** sets limits for one user.

1. Choose the user in **User**.
2. Change the fields you need in **Call policy for {username}**.
3. Click **Save user policy**. To drop every override for that user, click **Remove all overrides**.

**Expected result:** the **Effective call policy** list shows the limits that apply. The notice "Overrides removed for {username}." appears after a removal.

### Call policy precedence

Each call's limit is resolved in this order:

1. **User override.** If the user has a value for the field, it is used. An explicit `0` counts as set.
2. **Global default.** If there is no user override for the field, the default is used.
3. **Installation value.** If neither layer sets the field, the installation value is used.

The result is then capped by the installation value. A default or override looser than the installation cannot raise a limit above it. A user override replaces the default for that user, so it can loosen the default, but never past the installation cap.

Cost is resolved the same way: the installation cost limit, if set, caps the value from the user or the defaults.

Allow and deny lists combine differently:

- **Deny** is the union of the installation list, the global default and the user. A matching deny refuses the call. No layer can remove another layer's deny.
- **Allow** is the installation allow list, if one is set, plus one more group. That group is the user's allow list if it is not empty, and otherwise the global default's allow list. A destination must match every group that applies.

Changes apply to the next call. The defaults are read on every call. The installation values are read at startup, so they change only after a restart.

### Storage and retention

**Storage and retention** is read-only. It shows **Recordings by status** and the retention windows. "Set by the operator." means the installation sets these values. Change them as described in [Retention](retention.md).

### Private AI endpoints

Private AI endpoints are addresses listed in the installation's `CALLHARBOR_AI_PRIVATE_NETWORKS`. The **Operator allowlist** section lists them. An administrator cannot add an address in the web app.

Under **Who can use private AI endpoints**, choose one of these and click **Save endpoint access**:

- **All users**: any user's AI profile can reach a private address on the operator's allowlist.
- **Administrators only**: only administrator-owned profiles can reach private addresses.

**Default.** A new installation starts with **Administrators only**. An installation that already had users when this setting was introduced keeps **All users**.

**Upgrade warning.** After an upgrade from an installation that already had users, the setting stays **All users**, so existing private gateways keep working. Switch to **Administrators only** if ordinary users should not reach private endpoints. Then move any private gateway that users rely on to an administrator-owned profile.

To give users a private gateway while the setting is **Administrators only**, create an AI profile you own that uses the private address, then share it with the users who need it. See [Sharing](#sharing).

**Expected result:** the change applies to the next call or validation. A user whose own profile uses a private address is refused the next time it is used or validated. The switch to **Administrators only** asks you to confirm: **Switch to administrators only** or **Keep current setting**.

Each change is audited as `ai_endpoint_policy.update`.

## Sharing

Open **Administration**, then **Sharing**. This tab shows the installation default AI profile, and the AI profiles and Telnyx profiles you own.

### Installation default AI profile

1. Choose a profile in **Installation default AI profile**, or **No default**.
2. Click **Save default**.

**Expected result:** the notice "Installation default set to {name}." appears. Setting a default does not share the profile with any user. Use a grant to give a user access.

### Share an AI profile with users

1. In the profile's section, click **Share with users**.
2. Choose a user in **User to share with**.
3. Click **Share with user**.

**Expected result:** the user sees the profile as read-only in their own **AI profiles** list. The user's calls use your key. The key never appears in the page, in the list or in the API.

To stop sharing, click **Stop sharing with {username}**, then click **Stop sharing** to confirm. Use **Keep sharing** to cancel. New calls of that user stop using the profile at once. Calls already in progress are not affected.

**Restriction:** ChatGPT-account profiles cannot be shared or used as the installation default. The page says "ChatGPT-account profiles cannot be shared or used as the installation default."

For how a grantee's calls use a shared profile, see [AI profiles](ai-profiles.md#sharing-an-ai-profile).

## Audit log

Open **Administration**, then **Audit log**. The log lists events, newest first.

1. Enter filters under **Filter events**: **Actor**, **Target**, **Action**, **Outcome**, **From** and **To**.
2. Click **Apply filters**. To remove them, click **Clear filters**.
3. Click **Show details** on an event to see its detail. Click **Hide details** to close it.
4. Click **Load more events** for older events.

**Expected result:** the table shows only the matching events. The **Actor** and **Target** columns show usernames.

To review administrator reads of call content, filter **Action** to `admin.content_access`. Each row names the administrator, the owner, the resource and the reason.

**Notes:**

- Reading the log is not itself audited when it succeeds. Otherwise every read would add a row.
- A refused read by a non-administrator is audited as `audit.read` with outcome `denied`.
- The detail of an audit event holds fixed codes and counts only. It never holds a secret, a token, a session value, a key, a recording path or transcript text. Any new audit writer must keep this property.
- Audit retention is set by the installation. See [Retention](retention.md).

## Diagnostics

Open **Administration**, then **Diagnostics**. Click **Refresh diagnostics** to read the current state.

The page shows **Version**, **Features**, **Users**, **Calls by status** (including **Calls in progress**), **Failures in the last 24 hours**, **Profile connectivity**, **Storage** and **Retention**.

Use it first when something looks wrong.

- It shows counts, versions and states only. The page says: "Counts and states only. No call content, secrets or file paths are shown." It is safe to paste into a support thread.
- Only administrators can read it. A refused read is recorded in the audit log as a `denied` `diagnostics.read` row. Successful reads are not audited.
- `calls_enabled` is false when the call worker is not running. The server log says why calls are disabled at startup, for example a missing master key.

## Content access

Open **Administration**, then **Content access**. This is for support and investigation.

The tab shows "This access is recorded in the audit log." It opens at the gate **Open a user's calls**.

1. Choose a user in **User**.
2. Enter **Reason for access**. It is required and must be 3 to 200 characters.
3. Click **View calls**.

**Expected result:** the list **Calls for {username}** opens. Use **Status**, **Outcome** and **Search**, then **Apply filters**, to narrow it. Click **Load more calls** for more. Click **Change user** to choose another user.

**Rules:**

- **Nothing is browsed.** You name one user or one call. There is no list of content across users.
- **The reason is required.** It is trimmed, and must be 3 to 200 characters with no control characters. A reason that is too short, too long or has control characters is refused, and nothing is read or recorded.
- **The reason stays in memory.** The console never writes it to session or local storage, the address bar or browser history. It is sent with each read, and it is stored only in the audit log.
- **Every read is recorded before it happens.** A successful read writes an `admin.content_access` row naming you, the owner, the resource and your reason. If that row cannot be written, the read fails and returns no content.
- **Refused reads are recorded too.** A non-administrator is refused with a `denied` row. A call or user that does not exist is refused with a `denied` row and no target.
- **Playback writes one row per Range request.** A browser plays a recording by sending several `Range` requests for parts of the audio, for example for the start, a seek and the end. Each one is a separate read and writes its own row. Use the row count as the number of reads, not the number of listens.
- **The owner's view is unchanged.** Users see only their own calls. Administrator access exists only on the administrator screens and routes.
- **The request log does not keep the reason.** The access log records the route pattern, status and duration, but not the query string, so the reason is not in the log.

For the routes behind this tab, see [Administrator content access](api.md#administrator-content-access).

## Related pages

- [User guide](user-guide.md): what your users see and do.
- [Retention](retention.md): what is deleted, when, and how to lower limits safely.
- [Configuration](configuration.md): installation settings, including the private-network list.
- [AI profiles](ai-profiles.md) and [Telnyx setup](calls-telnyx.md): integration setup.
- [OpenID Connect sign-in](oidc.md) and [Remote MCP (OAuth)](oauth-mcp.md): sign-in and client approval.
- [REST API](api.md): every route the screens above use.
