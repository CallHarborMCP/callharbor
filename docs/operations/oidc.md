# OpenID Connect sign-in (optional)

CallHarbor can accept OpenID Connect (OIDC) sign-in next to local username and password accounts. It is off until you provide a provider file. Local sign-in keeps working whether or not OIDC is configured.

Read [Status and test scope](#status-and-test-scope) before you rely on this. No real identity provider has been verified.

## Status and test scope

- The OIDC flow is tested end to end against an independent OIDC simulator in a real browser. The simulator is test tooling, not an identity product. It follows the OIDC specification, but it is not a provider you can use.
- **No real identity provider has been verified.** That includes PocketID and any hosted service. Check a provider in your own environment before you depend on it.
- CallHarbor checks each ID token's signature, issuer, audience, expiry and nonce before it signs anyone in.

## 1. Check the prerequisites

Before you start, confirm all of these:

- CallHarbor is reachable at its public HTTPS origin, and `CALLHARBOR_PUBLIC_URL` is set to that origin in the runtime settings file. See [Public HTTPS and WSS](docker.md#public-https-and-wss). A configuration file does not start without it.
- An administrator account exists. OIDC providers are listed only after the first-run setup is finished.
- Your identity provider supports the authorization code flow with PKCE (`S256`) and the `nonce` parameter, and publishes discovery metadata at `{issuer}/.well-known/openid-configuration`.
- You can open the provider's admin screen and register a new OAuth client there.

## 2. Register the client at your provider

Create a confidential web client at the provider. Use these values:

| Setting | Value |
| --- | --- |
| Redirect URI (callback) | `{CALLHARBOR_PUBLIC_URL}/api/oidc/{id}/callback`, exactly. For example, `https://callharbor.example.com/api/oidc/office/callback` |
| Scopes | `openid`, `profile`, `email`, or the subset you list in the provider file |
| Client type | Confidential client with a client secret. The provider file requires a secret |
| Signing algorithm for ID tokens | `RS256`, `ES256` or `PS256`. CallHarbor accepts no other algorithm |
| PKCE | `S256`, required by the provider |

The redirect URI must match exactly, including scheme, host, port and the `id` you choose. A mismatch is the most common reason sign-in fails at the provider.

The provider must also:

- Give each user a stable `sub`. CallHarbor keys each identity on the pair (issuer, `sub`), not on email.
- Send an `iss` parameter on the callback when it supports RFC 9207. CallHarbor refuses a callback whose `iss` differs from the configured issuer. If the discovery document advertises `authorization_response_iss_parameter_supported: true`, a callback without `iss` is refused too.
- Put `iss`, `sub`, `aud` (including your `client_id`), `exp` and the `nonce` you sent into the ID token.

Save the client secret. You will put it in a file in step 3.

## 3. Write the provider file

Create a JSON file on the host. It is read once, at startup.

Save the provider file as `~/callharbor-oidc/oidc.json`, which is the `source` path in step 4. Create the secret file first, with only the secret and no other text. One trailing newline is removed. Write it with your editor, not on a command line.

```sh
mkdir -p ~/callharbor-oidc
touch ~/callharbor-oidc/office-secret && chmod 0644 ~/callharbor-oidc/office-secret
# Open ~/callharbor-oidc/office-secret in an editor and paste the client secret.
```

Then create the provider file:

```json
{
  "providers": [
    {
      "id": "office",
      "display_name": "Office sign-in",
      "issuer": "https://idp.example.com",
      "client_id": "callharbor",
      "client_secret_file": "/run/config/office-secret",
      "scopes": ["openid", "profile", "email"],
      "allow_signup": false
    }
  ]
}
```

Every field:

| Field | Required | Rules |
| --- | --- | --- |
| `id` | yes | Lowercase letters, digits and hyphens. 1 to 32 characters, starting with a letter or digit. Unique among providers. It appears in URLs. |
| `display_name` | yes | 1 to 64 characters. Shown on the sign-in button. |
| `issuer` | yes | An absolute `https` URL with no userinfo, query or fragment, at most 512 characters. `http` is allowed only for loopback hosts. It must equal the `iss` the provider publishes. Each issuer may appear once. |
| `client_id` | yes | 1 to 256 characters, no spaces. |
| `client_secret` | one of two | The secret inline, 1 to 512 characters. Avoid it: the secret then sits in the file. |
| `client_secret_file` | one of two | An absolute path to a file that holds the secret. Read at startup. The file must be readable by the container user (UID 65532). |
| `scopes` | no | Must include `openid`. Up to 10 entries, each up to 64 characters, with no duplicates. Default `["openid", "profile", "email"]`. |
| `allow_signup` | no | `true` or `false`. Default `false`. See [Signup](#signup). |

Set exactly one of `client_secret` and `client_secret_file`. Unknown fields are refused, and so is any content after the JSON object. The file is limited to 64 KiB. You can list up to 16 providers.

Errors name the field at fault, for example `providers[0].client_secret_file: file cannot be read`. They never print the secret or the file path.

**Permissions.** The container runs as UID 65532, which is not your host user, so a file readable only by its owner fails at startup. In testing, mode `0600` on the provider file gave `permission denied` in the log, and on the secret file gave `file cannot be read`. Mode `0644` works. With `0644`, every local user on the host can read the secret, so keep the host directory limited to trusted users. This restriction was not tested. See [Docker](#docker).

## 4. Mount the files in Docker

Use a Compose override next to `compose.yaml` and `.env`. Compose reads `compose.override.yaml` from the same directory automatically. Do not edit `compose.yaml`.

Create `compose.override.yaml`:

```yaml
services:
  callharbor:
    volumes:
      - type: bind
        source: /home/you/callharbor-oidc/oidc.json
        target: /run/config/oidc.json
        read_only: true
      - type: bind
        source: /home/you/callharbor-oidc/office-secret
        target: /run/config/office-secret
        read_only: true
```

Replace `/home/you/callharbor-oidc` with the absolute path of your host directory. Both `source` paths must be absolute.

Add this line to the runtime settings file (`~/.config/callharbor/runtime.env` by default):

```sh
CALLHARBOR_OIDC_CONFIG_FILE=/run/config/oidc.json
```

Apply the change:

```sh
docker compose config --quiet && docker compose up -d
```

Expected result: `docker compose config --quiet` prints nothing and exits `0`. `docker compose up -d` recreates the container. Then:

```sh
curl -fsS http://127.0.0.1:8080/api/oidc/providers
```

Expected result: a JSON list with your provider, for example `[{"display_name":"Office sign-in","id":"office"}]`. An empty list `[]` means that no administrator exists yet, or that the file did not load. Check the log: `docker compose logs callharbor`.

The override adds only these two read-only mounts. The default Compose service mounts the data volume, the backup directory and the master key, and nothing else.

## 5. Check the server started

After `up -d`, check the log for an error that names the configuration:

```sh
docker compose logs --tail=50 callharbor
```

These errors stop the container from starting. `restart: unless-stopped` makes Compose restart it, so the log repeats:

| Log message | Cause |
| --- | --- |
| `OIDC configuration: read OIDC configuration: open /run/config/oidc.json: permission denied` | The file is not readable by UID 65532 on the host. Fix the mode, then restart. |
| `OIDC configuration: ... read /run/config/oidc.json: is a directory` | The host path does not exist. Docker created an empty, root-owned directory at that path. Remove it, create the file, and restart. |
| `providers[0].client_secret_file: file cannot be read` | The secret file is missing, or is not readable by UID 65532. |
| `CALLHARBOR_PUBLIC_URL must be set when OIDC providers are configured` | Step 1 was skipped. |

## 6. Sign in with the provider

Sign-in with the provider works only after the linking step below, or when `allow_signup` creates the account. See [step 7](#7-link-an-existing-account) and [Signup](#signup).

1. Open the CallHarbor sign-in page. The page heading is **Sign in to CallHarbor**.
2. Click **Continue with Office sign-in** (the text is `Continue with` followed by your `display_name`).
3. Sign in at the provider.
4. Expected result: you return to CallHarbor and land on the page you asked for, signed in as the linked account.

If it fails, the sign-in page shows the error code in the URL, `/?oidc_error=<code>`. See [Troubleshooting](#troubleshooting).

## 7. Link an existing account

Linking is something a signed-in user does on purpose. It never happens during sign-in. CallHarbor never links by email address.

1. Sign in to CallHarbor with your password.
2. Open **Settings**, then **Sign-in methods**.
3. Click **Link Office sign-in** (the text is `Link` followed by your `display_name`).
4. Enter your current password in **Current password to link Office sign-in**, then click **Continue to Office sign-in**.
5. Sign in at the provider as the account you want to link.
6. Expected result: CallHarbor returns to **Settings**, and **Sign-in methods** shows "An identity provider account is linked to your CallHarbor account."

Linking refuses in these cases:

- A wrong password. The message is "That password is not correct," and the response is `403 password_invalid`. The password check shares the sign-in throttle: five wrong passwords lock the account for 15 minutes. A locked account gets `429 throttled` with `Retry-After: 900`.
- The provider account is already linked to a different CallHarbor account. The error is `identity_in_use`.
- Your account already has a provider link. The error is `already_linked`. Unlink it first.

If the provider is linked to another account, sign in with that account and unlink it there, or ask an administrator to do so.

## Signup

`allow_signup` decides what happens when a provider identity is not linked to any account.

**With `allow_signup: false` (the default):** the sign-in is refused with `not_linked`. Accounts are then created only by an administrator, and linked as in step 7.

**With `allow_signup: true`:** an unknown identity creates a new account:

- Role `user`. Sign-in never grants the administrator role.
- No password. Password sign-in fails for that account until an administrator sets one.
- The username comes from the provider's preferred username, or the email's local part when that is empty. It keeps only letters, digits, `.`, `_` and `-`, is cut to 48 characters, and gets a numeric suffix if it is taken. If nothing usable remains, sign-in fails with `signin_failed`.
- Signup never attaches to an existing account, even when the email matches.

Turn signup on only if you trust the provider to decide who may sign in.

## Unlinking

- **A user with a password** unlinks from **Settings**, then **Sign-in methods**, with **Unlink identity provider**. The request is `DELETE /api/oidc/identity`. Expected result: the page shows the provider as not linked.

**What happens to the unlinked identity.** Unlinking removes only the link. The provider account stays in the provider. Its next sign-in is handled as an unknown identity:

- With `allow_signup: false`, the sign-in is refused with `not_linked`.
- With `allow_signup: true`, CallHarbor creates a **new, separate** account for it. That account has no password and is not your original account. Turn signup off before you unlink an account you do not want duplicated.
- **A user with no password** cannot unlink. The response is `409 password_required`. This prevents a lockout. An administrator sets a password first.
- **An administrator** can unlink any user's provider in the user list. The action is **Unlink SSO**, and it appears only for linked users. It is audited as `user.oidc_unlink` with `{"by":"admin"}`.
- A user who is not linked gets `404 not_linked`.
- A refused attempt by a non-administrator is audited as a denied `user.oidc_unlink`.

**Unlinking does not end existing sessions.** The user keeps the sessions they have. Sign-in with the provider stops working after the unlink, and password sign-in is unchanged.

**Lockout risk.** Do not remove the last working sign-in method for a user. If the provider is lost and the account has no password, an administrator must set one before unlinking. Keep at least one administrator with a password.

**Keep password login.** Local sign-in is not removed by OIDC. Keep it available for administrators.

## Sign-in and linking states

| Situation | Result |
| --- | --- |
| No administrator exists yet | The provider list is `[]`. Starting sign-in redirects to `/?oidc_error=setup_required`. Linking returns `409 setup_required`. |
| Provider list is empty and an administrator exists | No provider is configured. Check the path in `CALLHARBOR_OIDC_CONFIG_FILE` and the mount in step 4. |
| Account is deactivated | Sign-in with its linked provider fails with `signin_failed`. |
| Password reset | Ends the user's sessions and remote app connections. Password sign-in uses the new password. |

## What sign-in proves and does not prove

A successful sign-in proves that the provider authenticated the person who controls the linked `sub`, for the issuer you configured, and that CallHarbor accepted the ID token: signature, issuer, audience, expiry and nonce. It also shows that the sign-in state was used once, and that the browser which started the sign-in is the one that finished it.

It does not prove:

- That the provider is correct, secure or well run. CallHarbor trusts the issuer you configured.
- That the provider account is the person you think, unless you linked it yourself, or signup is on and you trust the provider's account rules.
- That the provider is what you intend to use in production. No real identity provider has been verified. See [Status and test scope](#status-and-test-scope).
- That ending a CallHarbor session ends the provider session.

## Logout

Signing out uses `DELETE /api/session`. It ends the CallHarbor session only.

**CallHarbor does not perform provider logout.** After you sign out, clicking **Continue with ...** may sign you straight back in at the provider, without a password. To end the provider session too, sign out at the provider directly.

## Pending sign-in limits

Each sign-in or link start stores a pending flow for 10 minutes until it is used or expires. Two limits apply:

- **Per client address:** 8 pending flows from one address.
- **Total:** 256 pending flows across all clients.

A refused start returns `503 busy` with `Retry-After: 30`. The server logs a warning, `OIDC pending sign-in cap reached`, with `scope=client` or `scope=total`.

The client address follows the same rules as the OAuth rate limits. See [Behind a reverse proxy](oauth-mcp.md#behind-a-reverse-proxy).

## Troubleshooting

| Symptom | Check | Fix |
| --- | --- | --- |
| No provider button | `curl -fsS http://127.0.0.1:8080/api/oidc/providers` returns `[]` | If no administrator exists, finish setup first. Otherwise check step 5 in the log. |
| Server does not stay up | `docker compose logs --tail=50 callharbor` | Use the message table in step 5. |
| Server refuses to start, naming `CALLHARBOR_PUBLIC_URL` | The runtime file | Set `CALLHARBOR_PUBLIC_URL` to the HTTPS origin, then apply. |
| Provider shows a redirect URI error | The provider's registered redirect URI | Make it exactly `{CALLHARBOR_PUBLIC_URL}/api/oidc/{id}/callback`. |
| `/?oidc_error=token_invalid` | Client ID, `iss` and the server clock | Check `client_id` in the file. Check that `issuer` equals the provider's `iss` exactly. Check the server's clock. |
| `/?oidc_error=unavailable` | Server can reach the provider's discovery and token endpoints | Test from the host with `curl -fsS https://idp.example.com/.well-known/openid-configuration`. Local sign-in still works. |
| `/?oidc_error=not_linked` | Account link | Link the account (step 7), or enable signup. |
| `/?oidc_error=signin_failed` | Account state | The account may be deactivated, or signup could not pick a username. |
| `/?oidc_error=state_invalid` | Timing | The sign-in window (10 minutes) passed, or the browser that started the sign-in is not the one that returned. Start again from the sign-in page. |
| `/?oidc_error=setup_required` | Setup | Finish the first-run setup for CallHarbor. |
| `/?oidc_error=provider_error` | Provider | You denied consent, or the provider returned an error. Try again; the provider's message is not shown. |
| `/settings?oidc_error=identity_in_use` | Linking | The provider account belongs to another CallHarbor account. |
| `/settings?oidc_error=already_linked` | Linking | Unlink the existing provider first. |
| `503 busy` from a start | Pending limit | Wait 30 seconds. See [Pending sign-in limits](#pending-sign-in-limits). |

## Callback error codes

Errors go to `/?oidc_error=<code>` for sign-in and `/settings?oidc_error=<code>` for linking. A state that is refused before it is used always goes to `/`.

| Code | Meaning |
| --- | --- |
| `state_invalid` | State missing, forged, expired or already used, or the binding cookie is missing or belongs to another flow. |
| `provider_error` | Consent was denied, or the provider returned an error. Its text is not shown. |
| `token_invalid` | The ID token failed verification: signature, issuer, audience, expiry or nonce. Also a refused `iss` or an unaccepted algorithm. |
| `not_linked` | The identity is unknown and signup is off. |
| `signin_failed` | The linked account is inactive, or no username could be made when signup is on. |
| `identity_in_use` | The identity belongs to another account (linking only). |
| `already_linked` | The account already has a link (linking only). |
| `unavailable` | The provider could not be reached. |
| `setup_required` | No administrator exists yet. |

## Routes

| Method | Path | Purpose | Auth |
| --- | --- | --- | --- |
| `GET` | `/api/oidc/providers` | Lists `[{"id","display_name"}]`. `[]` when OIDC is off or setup is pending. | Public |
| `GET` | `/api/oidc/{id}/login?return_to=` | Starts sign-in. Redirects to the provider. | Public |
| `GET` | `/api/oidc/{id}/callback` | The provider returns here. | Binding cookie |
| `POST` | `/api/oidc/{id}/link` | Starts linking. Body `{"password": "..."}`. Returns `{"authorization_url"}`. | Session and CSRF |
| `GET` | `/api/oidc/identity` | `{"linked": bool}` for the signed-in account. | Session |
| `DELETE` | `/api/oidc/identity` | Unlinks the caller's provider. `204`. | Session and CSRF |
| `DELETE` | `/api/users/{id}/oidc` | Administrator unlinks a user's provider. `204`. Audited. | Admin and CSRF |

When OIDC is off, the other OIDC routes return `404 not_found`. An unknown provider `id` returns `404 not_found`.

`return_to` is accepted only as a same-origin path that starts with a single `/`. Anything else, including absolute URLs, `//` paths, backslashes and control characters, becomes `/`.

## Security notes

- State, nonce and PKCE verifier are stored on the server and used once. A replayed state or code, a forged or expired state, a missing or mismatched binding cookie, and a wrong nonce are all refused.
- The accepted ID token signing algorithms are `RS256`, `ES256` and `PS256`. The list is fixed in CallHarbor. Discovery does not widen or narrow it. Any other algorithm, including `none` and `HS256`, is refused as `token_invalid`.
- Provider error text is never shown or logged.
- Client secrets are never returned by any API and never logged.
- The binding cookie `callharbor_oidc_binding` is `HttpOnly`, `Secure` and `SameSite=Lax`.

## Docker

The image runs as UID 65532 and has no shell. The provider file and any secret file must be readable by that UID, and each mount is read-only. Step 4 is the supported form. Its `source` paths must already exist as files: if a `source` path is missing, Docker creates an empty root-owned directory there, and the server fails with `is a directory`. The default Compose service mounts neither file. See [Docker](docker.md#2-install-and-start) for the rest of the Compose setup.
