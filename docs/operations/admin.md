# Administration

This page covers the administrator features of the REST API. The route table
and error codes are in [api.md](api.md). Each feature is added in its own slice,
and this page is extended as they land.

## Ending a user's sessions

An administrator can end every live web session and every live OAuth connection
of another user:

```
POST /api/v1/users/{user_id}/sessions/revoke
```

The request needs an administrator session and the `X-CSRF-Token` header. The
revocation and its audit row are written in one transaction, so either both
happen or neither does. A revoked session cookie stops authenticating at once.

Use it to contain a suspected compromise without deactivating the account. To
stop a user from signing in at all, deactivate the account, which also revokes
its sessions.

Rules:

- You cannot end your own sessions through this route. Sign out instead.
- The route acts only on the target user's sessions and grants. It never reads or
  changes another user's data.

The user list (`GET /api/users`) and the user view (`GET /api/users/{id}`) show
`active_sessions` and `oauth_connections` to administrators, so you can see what
a revocation would end before you run it.

## Call policy precedence

Each call's limits come from three layers, in this order:

1. **Per-user override** (`PUT /api/v1/users/{user_id}/call-policy`). If the
   user has a value set, it is used. An explicit `0` counts as set.
2. **Global default** (`PUT /api/v1/admin/call-policy-defaults`). If there is no
   override for the field, the default is used.
3. **Installation value** from the environment. If neither layer sets the field,
   the installation value is used.

The result is then capped by the installation value. A default or override
looser than the installation cannot raise the limit above it. A default tighter
than the installation applies to users without an override. A user override
replaces the default for that user, so it can loosen the default, but never past
the installation cap.

Allow and deny lists combine differently:

- **Deny** is the union of the installation, the defaults and the user. Any
  matching deny refuses the call, and no layer can remove another layer's deny.
- **Allow** is the installation allow group, if one is set, plus one more group.
  That group is the user's allow list if it is not empty, and otherwise the
  defaults' allow list. A destination must match every group that applies.

Cost is resolved like a numeric limit. The installation cost, if set, caps the
value from the user or the defaults.

The defaults are read on every call, so a change takes effect on the next call
without a restart. The installation values are read at startup.

## Reading the audit log

```
GET /api/v1/audit-events
```

Returns audit events newest first, with filters for actor, target, action,
outcome and a time range, and cursor paging. See [api.md](api.md#audit-log) for
the parameters and response.

Two things to know:

- Reading the log is not itself audited when it succeeds. Otherwise every read
  would add a row, and the log would grow with its own reads.
- A refused read, from a non-administrator, is audited as `audit.read` with
  outcome `denied`.

### Audit detail review

The `detail` field of an audit row is read back as a JSON object. Before this
endpoint exposed it, every existing writer of `detail_json` was reviewed. Each
one writes either a fixed JSON constant or a fixed code encoded with `json` or
`%q`. None writes a secret, a token, a session value, a key, a recording path or
transcript text. A row whose detail does not parse as an object is shown as `{}`.

Any new audit writer must keep this property. Its detail must contain only fixed
codes and counts.

## Reading a user's call content

Administrators can read another user's call content through the
`/api/v1/admin/...` routes. This is for support and investigation, and it is
deliberately narrow. See [api.md](api.md#administrator-content-access) for the
routes.

- **Nothing is browsed.** You name one user or one call. There is no list of
  content across users.
- **You must give a reason.** Each read needs a `reason` query parameter of 3 to
  200 characters with no control characters, such as a ticket number. A read
  without a valid reason returns `400` and reads nothing. The reason travels in
  the API query string (`?reason=...`), so the browser sends it with every
  request in the read. The web console keeps it in memory only: it is never
  written to session or local storage, the address bar or browser history.
- **What the request log keeps.** The access log records the matched route
  pattern (for example `GET /api/v1/admin/calls/{call_id}/recording/audio`), the
  status and the duration. It does not record the query string, so the reason is
  not in the log, and it does not record the call or user id from the path. A
  request that matches no route is logged as `unmatched`. This is covered by
  `TestAccessLogOmitsReasonOnAdminContentRoute` in `internal/observability`.
  Reasons are kept only in the audit log, as described below.
- **Every read is recorded before it happens.** A successful read writes an
  `admin.content_access` row to the audit log, naming you, the owner, the resource
  and your reason. If that record cannot be written, the read fails and returns no
  content.
- **Refused reads are recorded too.** A non-administrator gets `403` and a
  `denied` row. A call or user that does not exist gets `404` and a `denied` row
  with no target.
- **The owner's view is unchanged.** Users still see only their own calls. An
  administrator who uses the owner endpoints for another user's call still gets
  `404`.

- **Playback writes one row per request.** A browser plays a recording by
  sending several `Range` requests, for example for the first chunk, a seek and
  the tail. Each request is a separate read, so each one writes its own
  `admin.content_access` success row. A measured playback of three Range requests
  writes three rows, and a later full read without `Range` writes one more (four
  in total). Rows are not merged per playback. Use the row count as the number of
  reads, not the number of listens. This is checked by
  `TestAdminRecordingAudioRangeWritesOneRowPerRequest` in `internal/api`.

To review administrator reads, filter the audit log by action:

```
GET /api/v1/audit-events?action=admin.content_access
```

Each row names the administrator, the owner, the resource and the reason. The
content read that followed also has its own row, such as `transcript.read`, with
the administrator as actor and the owner as target.

## Retention and storage

Storage usage and the last retention pass are described in
[api.md](api.md#storage-usage) and [retention.md](retention.md).

## Diagnostics

`GET /api/v1/admin/diagnostics` gives one read of the installation's state:
version, uptime, schema version, whether calls are enabled and the master key is
loaded, user and call counts, the reasons for the last 24 hours of call
failures, profile connectivity and storage sizes. Use it first when something
looks wrong. See [api.md](api.md#diagnostics) for every field.

- It shows counts, versions and states only. It never shows a secret, a call's
  content, a phone number or a filesystem path, so it is safe to paste into a
  support thread.
- Only administrators can read it. A refused read is recorded in the audit log as
  a `denied` `diagnostics.read` row. Successful reads are not audited, because
  they change nothing and expose nothing beyond the counts.
- `calls_enabled` is `false` when the installation has no public origin or no
  master key. Calls then fail closed, and the diagnostics show why.

## Sharing AI profiles and private AI endpoints

Administrators can share an AI profile they own with users, using
`PUT /api/v1/ai-profiles/{profile_id}/grants/{user_id}`. A grantee's calls use
the owner's key, and the key is never returned to anyone. See
[ai-profiles.md](ai-profiles.md#sharing-an-ai-profile).

Private AI endpoints (addresses listed in `CALLHARBOR_AI_PRIVATE_NETWORKS`) are
governed by `GET`/`PUT /api/v1/admin/ai-endpoint-policy`:

- `administrators` is the default for a new installation. A user's own profile
  on a private address is refused at dial time, and validation reports
  `endpoint_blocked`. To give users a private gateway, move it to an
  administrator-owned profile and grant that profile to the users who need it.
- An installation that already had users when migration 0016 ran keeps
  `all_users`, so an upgrade does not break existing private gateways. That
  setting lets any user's profile reach a listed private address. **Switch to
  `administrators` if ordinary users should not reach private endpoints.** Then
  move any private gateway that users rely on to an administrator-owned profile.

The setting is checked on every call and every validation, so a change applies
to the next call. Each change is audited as `ai_endpoint_policy.update`.

The installation default is read and written through
`GET`/`PUT /api/v1/admin/ai-profile-default`. The admin settings are audited as
follows. Reads and writes that a non-administrator refuses are recorded as
`denied` rows under the caller's real role; successful reads are not audited.

| Action | Written when |
| --- | --- |
| `ai_endpoint_policy.update` | A change to the endpoint policy succeeds, or a non-administrator or invalid write is refused |
| `ai_endpoint_policy.read` | A non-administrator reads the endpoint policy, and is refused |
| `ai_profile.installation_default` | A change to the installation default succeeds, or a write is refused |
| `ai_profile_default.read` | A non-administrator reads the installation default, and is refused |
| `ai_profile.grant`, `ai_profile.revoke` | A grant or revoke succeeds, or is refused (`denied`) |
| `ai_profile.grants_list` | A grant list is refused (`denied`). A successful list is not audited |
