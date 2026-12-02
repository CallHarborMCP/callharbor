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

## Retention and storage

Storage usage and the last retention pass are described in
[api.md](api.md#storage-usage) and [retention.md](retention.md).
