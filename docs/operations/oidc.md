# OpenID Connect sign-in (optional)

CallHarbor can accept OpenID Connect (OIDC) sign-in next to local username and password accounts. OIDC is off until you provide a provider file. Local sign-in works either way.

## Status and test scope

- The OIDC flow has been tested in a real browser against an independent OIDC simulator. The simulator is test tooling. It is not a provider you can use.
- **No real identity provider has been verified.** That includes PocketID and hosted services. Test your own provider before you rely on it.

## 1. Check the prerequisites

Confirm all of these before you start:

- CallHarbor is reachable at its public HTTPS origin, and `CALLHARBOR_PUBLIC_URL` is set to that origin in the runtime settings file. See [Public HTTPS and WSS](docker.md#public-https-and-wss). Startup fails when a provider file is set and `CALLHARBOR_PUBLIC_URL` is not.
- The first administrator exists. The provider list stays empty until first-run setup is finished.
- Your provider supports the authorization code flow with PKCE (`S256`), sends a `nonce` in the ID token, and publishes discovery metadata at `{issuer}/.well-known/openid-configuration`.
- The provider's published issuer does not end in `/`. CallHarbor does not support an issuer with a trailing slash. Check it with `curl` and `jq`, using your provider's address:

  ```sh
  curl -fsS https://idp.example.com/.well-known/openid-configuration | jq -r .issuer
  ```

  Expected result: the issuer URL, with no `/` at the end. Use this exact value as `issuer` in step 4.
- You can open the provider's admin screen and register a new client there.

## 2. Register the client at the provider

Create a confidential web client at the provider with these settings:

| Setting | Value |
| --- | --- |
| Redirect URI (callback) | `{CALLHARBOR_PUBLIC_URL}/api/oidc/{id}/callback`, exactly. For example, `https://callharbor.example.com/api/oidc/office/callback` |
| Client type | Confidential, with a client secret. The provider file requires a secret |
| Token endpoint authentication | Nothing to configure. CallHarbor first sends the client ID and secret with HTTP Basic (`client_secret_basic`). If the token request fails, it retries with the same values in the form body (`client_secret_post`). The test simulator accepts both. A provider that accepts only one of them was not tested |
| Scopes | `openid` (required), plus `profile` and `email`, or the other scopes you list in the provider file |
| ID token signing algorithm | `RS256`, `ES256` or `PS256`. CallHarbor accepts no other algorithm |
| PKCE | `S256` |

The redirect URI must match exactly, including scheme, host, port and the `id` you choose. A mismatch is the most common reason sign-in fails at the provider.

The provider must also:

- Give each user a stable `sub`. CallHarbor keys each identity on the pair (issuer, `sub`), not on email.
- Send an `iss` parameter on the callback when discovery advertises `authorization_response_iss_parameter_supported: true`. CallHarbor refuses a callback without `iss` in that case, and any callback whose `iss` differs from the configured issuer.
- Put `iss`, `sub`, `aud` (including your `client_id`), `exp` and the `nonce` in the ID token.

Keep the client secret. You will put it in a file in step 3.

## 3. Create the secret file and the provider file

Use a directory on the host that only your user can enter. The examples use `~/callharbor-oidc`.

**Secret file.** The container reads this file as UID 65532. Use owner `65532:65532` with mode `0400`, the same pattern as the master key in [Docker](docker.md#2-install-and-start). The commands below create it as root, under `umask 077`, so no other user can read it at any point, and they never put the secret on a command line or in shell history.

1. Create the directory:

   ```sh
   install -d -m 0700 ~/callharbor-oidc
   ```

2. Enter the secret with a hidden prompt, then write it to the file. Run this in bash:

   ```sh
   read -r -s -p "Client secret: " OIDC_SECRET; echo
   printf '%s' "$OIDC_SECRET" | sudo bash -c 'set -euo pipefail; set -C; umask 077; cat > "$1"; chown 65532:65532 "$1"; chmod 0400 "$1"' _ ~/callharbor-oidc/office-secret
   unset OIDC_SECRET
   ```

   Expected result: the prompt shows nothing as you type, and `sudo` asks for your password in the terminal. The command prints nothing. `set -C` makes the command fail if the file already exists, so an old secret is never overwritten silently. If it fails with `cannot overwrite existing file`, check the file, then delete it only if you are sure it is not in use.

3. Check the owner and mode:

   ```sh
   sudo stat -c 'owner=%u:%g mode=%a' ~/callharbor-oidc/office-secret
   ```

   Expected result: `owner=65532:65532 mode=400`.

**Provider file.** This file holds no secret. It only names the secret file. It is owned by your user and mode `0644`, so the container can read it:

```sh
install -m 0644 /dev/null ~/callharbor-oidc/oidc.json
```

Open `~/callharbor-oidc/oidc.json` in an editor and add the content in step 4 below.

Do not make the provider file `0600`. The container then cannot read it, and startup fails with `permission denied`. See [step 6](#6-check-the-server-started).

## 4. Write the provider file

The file is JSON. This example uses the container path `/run/config/office-secret` for the secret file, which step 5 mounts from the host path you created above:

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

Fields:

| Field | Required | Rules |
| --- | --- | --- |
| `id` | yes | Lowercase letters, digits and hyphens. 1 to 32 characters, starting with a letter or digit. Unique among providers. It appears in URLs |
| `display_name` | yes | 1 to 64 characters. Shown on the sign-in button |
| `issuer` | yes | An absolute `https` URL of at most 512 bytes, with no userinfo, query or fragment. `http` is allowed only for loopback hosts. It must equal the `issuer` the provider publishes. CallHarbor removes a trailing `/` from this value, so a provider whose published issuer ends in `/` cannot be used: sign-in fails with `unavailable`. Each issuer may appear in one provider only |
| `client_id` | yes | 1 to 256 bytes, with no spaces, tabs or line breaks |
| `client_secret` | one of two | The secret inline, 1 to 512 bytes. Avoid it: the secret is then in the file |
| `client_secret_file` | one of two | An absolute path, as the container sees it, to a file that holds the secret. The file is read at startup, and its trailing line breaks are removed. It must hold 1 to 512 bytes |
| `scopes` | no | Must include `openid`. 1 to 10 entries, each up to 64 bytes, with no whitespace, quotes, backslashes or duplicates. An empty list is refused. If omitted, the default is `["openid", "profile", "email"]` |
| `allow_signup` | no | `true` or `false`. Default `false`. See [Signup](#signup) |

Set exactly one of `client_secret` and `client_secret_file`. Unknown fields are refused, and so is any content after the JSON object. The file is limited to 64 KiB. You can list up to 16 providers.

Errors name the field at fault, for example `providers[0].client_secret_file: file cannot be read`. They never print the secret or the file path.

## 5. Mount the files in Docker

Use a Compose override file next to `compose.yaml` and `.env`. Compose reads `compose.override.yaml` from that directory automatically. Do not edit `compose.yaml`.

1. Create `compose.override.yaml`. Replace `/home/you` with your home directory's absolute path. Write the paths out in full, not with `~`.

   ```yaml
   services:
     callharbor:
       volumes:
         - type: bind
           source: /home/you/callharbor-oidc/oidc.json
           target: /run/config/oidc.json
           read_only: true
           bind:
             create_host_path: false
         - type: bind
           source: /home/you/callharbor-oidc/office-secret
           target: /run/config/office-secret
           read_only: true
           bind:
             create_host_path: false
   ```

   `create_host_path: false` is the same setting the default `compose.yaml` uses for the backup directory. With it, a missing source file stops `up` with an error, and Docker does not create a directory in its place.

2. Add this line to the runtime settings file (`~/.config/callharbor/runtime.env` by default):

   ```sh
   CALLHARBOR_OIDC_CONFIG_FILE=/run/config/oidc.json
   ```

3. Apply the change:

   ```sh
   docker compose config --quiet && docker compose up -d
   ```

   Expected result: `docker compose config --quiet` prints nothing and exits `0`. `docker compose up -d` recreates the container.

4. Check the provider list:

   ```sh
   curl -fsS http://127.0.0.1:8080/api/oidc/providers
   ```

   Expected result: a JSON list with your provider, for example `[{"id":"office","display_name":"Office sign-in"}]`. Until the first administrator exists, the list is `[]`, and that is expected.

If `up` fails before the container starts, Docker prints `bind source path does not exist` and names the missing source. Create the file at that path, then run `docker compose up -d` again.

The override adds only these two read-only mounts. The default Compose service mounts the data volume, the backup directory and the master key, and nothing else.

## 6. Check the server started

After `up -d`, read the log:

```sh
docker compose logs --tail=50 callharbor
```

If the server stops, the container restarts because of `restart: unless-stopped`, and the log repeats the error. The messages are listed in [Troubleshooting](#troubleshooting).

## 7. Link an existing account

Link a provider account before you sign in with it. Linking is something a signed-in user does on purpose. CallHarbor never links accounts by email address, and sign-in never links them.

Linking needs a password. An account with no password cannot link.

1. Sign in to CallHarbor with your password.
2. Open **Settings**, then **Sign-in methods**. Expected result: the **Sign-in methods** heading appears, with a button **Link Office sign-in**. The button text is `Link` followed by your provider's `display_name`.
3. Click **Link Office sign-in**. In **Current password to link Office sign-in**, enter your CallHarbor password, then click **Continue to Office sign-in**.
4. Sign in at the provider as the account you want to link.
5. Expected result: CallHarbor returns to **Settings** and shows the message **Sign-in method linked to your account.** The page then shows **An identity provider account is linked to your CallHarbor account.**

The browser ends on `/settings/sign-in`. The server redirects to `/settings?oidc_linked=1`, and the web app moves the result to the Sign-in methods page.

If linking fails, the page shows a message from the table in [Troubleshooting](#troubleshooting).

## 8. Sign in with the provider

1. Open the CallHarbor sign-in page. The heading is **Sign in to CallHarbor**.
2. Click **Continue with Office sign-in**. The button text is `Continue with` followed by the `display_name`.
3. Sign in at the provider.
4. Expected result: CallHarbor opens the home page, signed in as the linked account.

The provider button always returns to the home page. It cannot return you to a page you were on, such as a connection approval. If you need to approve something, sign in with your password instead, or open the approval link again after signing in.

If sign-in fails, the sign-in page shows a message from the table in [Troubleshooting](#troubleshooting).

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

### Who can unlink

- **A user with a password** unlinks from **Settings**, then **Sign-in methods**, with **Unlink identity provider**. Expected result: the message **Linked sign-in method removed.** and the provider shown as not linked. The request is `DELETE /api/oidc/identity`.
- **A user with no password** cannot unlink. The server refuses with `409 password_required`, and the page says to set a password first. This prevents a lockout. An administrator sets the password first.
- **An administrator** can unlink any user's provider from the user list, with **Unlink SSO** on that user's row. The server also refuses this with `409 password_required` for a user with no password, so reset that user's password first. The action is audited as `user.oidc_unlink`. A refused attempt by a non-administrator is audited as a denied `user.oidc_unlink`.
- A user who is not linked gets `404 not_linked`.

### What happens afterwards

- The link is removed. The provider account still exists at the provider.
- The provider account's next sign-in is treated as an unknown identity. With `allow_signup: false`, it is refused with `not_linked`. With `allow_signup: true`, CallHarbor creates a **new, separate** account for it, with no password. That account is not the original one. Turn signup off before you unlink an account you do not want duplicated.
- Unlinking does not end existing sessions. Password sign-in is unchanged.

### Lockout risk and password login

Do not remove the last working sign-in method for a user. If a user has no password and the provider is lost, an administrator must set a password before the user can sign in. Keep at least one administrator with a password. OIDC never removes local password sign-in.

## Sign-in and linking states

| Situation | Result |
| --- | --- |
| No administrator exists yet | The provider list is `[]`. Starting sign-in redirects to `/?oidc_error=setup_required`. Linking returns `409 setup_required` |
| The provider list is empty, and an administrator exists | No provider is configured. Check `CALLHARBOR_OIDC_CONFIG_FILE` and the mount in step 5 |
| The account is deactivated | Sign-in with its linked provider fails with `signin_failed` |
| An administrator resets the user's password | Ends the user's web sessions and connected apps. See [Connected apps](oauth-mcp.md#6-review-and-revoke-access) |

## What sign-in proves and does not prove

A successful sign-in proves that the provider authenticated the person who controls the linked `sub`, for the issuer you configured. It also shows that CallHarbor accepted the ID token (signature, issuer, audience, expiry and nonce), that the sign-in state was used once, and that the browser which started the sign-in is the one that finished it.

It does not prove:

- That the provider is correct, secure or well run. CallHarbor trusts the issuer you configured.
- That the provider account belongs to the person you expect, unless you linked it yourself, or signup is on and you trust the provider's account rules.
- That the provider is what you should use in production. No real identity provider has been verified. See [Status and test scope](#status-and-test-scope).
- That ending a CallHarbor session ends the provider session.

## Logout

Signing out uses `DELETE /api/session`. It ends the CallHarbor session only.

CallHarbor does not log you out of the provider. After you sign out, **Continue with Office sign-in** may sign you straight back in at the provider, without a password. To end the provider session too, sign out at the provider directly.

## Pending sign-in limits

Each sign-in or link start stores a pending flow for 10 minutes, until it is used or expires. Two limits apply:

- **Per client address:** 8 pending flows from one address.
- **Total:** 256 pending flows across all clients.

A refused start returns `503 busy` with `Retry-After: 30`. The server logs a warning, `OIDC pending sign-in cap reached`, with `scope=client` or `scope=total`.

The client address follows the same rules as the OAuth rate limits. See [Behind a reverse proxy](oauth-mcp.md#behind-a-reverse-proxy).

## Troubleshooting

Sign-in errors are shown on the sign-in page as the fixed message in the table. The address bar then loses the `oidc_error` parameter, so the message is the thing to look for. Linking errors appear on **Sign-in methods**. The code is what the server returns, for checks with `curl` or the logs.

| Message shown | Code | Where it appears | Cause and fix |
| --- | --- | --- | --- |
| Finish creating the first administrator account before signing in with a provider. | `setup_required` | Sign-in page | No administrator exists. Finish first-run setup. |
| The sign-in attempt expired or was already used. Start again. | `state_invalid` | Sign-in page | The 10-minute window passed, or the browser that started the sign-in is not the one that returned. Start again from the sign-in page. |
| The identity provider did not complete sign-in. Try again. | `provider_error` | Sign-in page | You denied consent, the provider returned an error, or the provider refused the token request, for example because the client ID or secret is wrong. The provider's text is not shown. Try again. If it repeats, check `client_id` and the secret file from step 3, and restart CallHarbor after a change. |
| The identity provider's response could not be verified. Try again. | `token_invalid` | Sign-in page | Check that `client_id` matches, that `issuer` equals the provider's `iss` exactly, that the provider's `iss` parameter is sent, and that the server clock is correct. |
| This identity is not linked to a CallHarbor account. | `not_linked` | Sign-in page | Link the account first, in step 7. Or enable signup. |
| Sign-in with this identity provider is not available for this account. | `signin_failed` | Sign-in page | The account is deactivated, or signup could not pick a username. |
| This identity provider account is already linked to another CallHarbor user. | `identity_in_use` | Sign-in methods | The provider account is linked to a different CallHarbor account. Unlink it there, or use another provider account. |
| This account already has a linked identity provider account. | `already_linked` | Sign-in methods | Unlink the existing provider first. |
| The identity provider could not be reached. Try again later. | `unavailable` | Sign-in page (callback) | The server cannot reach the provider's discovery or token endpoints, or cannot use the discovery document. Test from the host with `curl -fsS https://idp.example.com/.well-known/openid-configuration`. If that works, compare its `issuer` with the provider file. They must match exactly, and an issuer that ends in `/` is not supported. Password sign-in still works. |
| That password is not correct. | `password_invalid` (`403`) | Sign-in methods | The current password is wrong. Five wrong passwords lock the account for 15 minutes. |
| The sign-in method could not be linked. Try again. | `throttled` (`429`, `Retry-After: 900`), or any other link failure | Sign-in methods | The page does not show the wait. After a lock, wait 15 minutes. |
| Set a password before removing the linked sign-in, so you can still sign in to CallHarbor. | `password_required` (`409`) | Sign-in methods | Unlinking needs a password. Ask an administrator to set one. |
| Enter your current password to link this sign-in method. | None (client-side) | Sign-in methods | The password field was empty. |
| Sign-in did not complete. Try again. | Any other code | Sign-in page | An unexpected code was returned. Check the server log. |

Startup and start-request problems do not use these messages:

| Symptom | Where it appears | Cause and fix |
| --- | --- | --- |
| `invalid mount config for type "bind": bind source path does not exist` | Output of `docker compose up` | A mount source is missing. Create the file at that path, then run `up -d` again. |
| Server restarts. The log shows `permission denied` on `/run/config/oidc.json` | `docker compose logs` | The provider file is not readable by UID 65532. Set mode `0644`, as in step 3, then `docker compose restart callharbor`. |
| Server restarts. The log shows `providers[0].client_secret_file: file cannot be read` | `docker compose logs` | The secret file is missing or not readable by UID 65532. Check the owner and mode in step 3. |
| Server restarts. The log shows `read /run/config/oidc.json: is a directory` | `docker compose logs` | The host source is a directory, not the file. Remove the directory, create the file, and run `up -d` again. |
| `CALLHARBOR_OIDC_CONFIG_FILE: requires CALLHARBOR_PUBLIC_URL` | `docker compose logs` | Set `CALLHARBOR_PUBLIC_URL` in the runtime file, then apply it. |
| `503` with `{"error":{"code":"busy"}}` when signing in | The browser shows a JSON page | Too many pending sign-ins. Wait 30 seconds. See [Pending sign-in limits](#pending-sign-in-limits). |
| `503` with `{"error":{"code":"unavailable"}}` when signing in | The browser shows a JSON page | The provider cannot be reached from the server, or its published `issuer` does not match the provider file. Test with `curl` and compare the `issuer`, as in the table above. |
| `404` with `{"error":{"code":"not_found"}}` | The browser shows a JSON page | The provider `id` in the URL does not match the file, or OIDC is off. |

## Routes

| Method | Path | Purpose | Auth |
| --- | --- | --- | --- |
| `GET` | `/api/oidc/providers` | Lists `[{"id","display_name"}]`. `[]` when OIDC is off or setup is pending | Public |
| `GET` | `/api/oidc/{id}/login?return_to=` | Starts sign-in and redirects to the provider | Public |
| `GET` | `/api/oidc/{id}/callback` | The provider returns here | Binding cookie |
| `POST` | `/api/oidc/{id}/link` | Starts linking. Body `{"password": "..."}`. Returns `{"authorization_url"}` | Session and CSRF |
| `GET` | `/api/oidc/identity` | `{"linked": bool}` for the signed-in account | Session |
| `DELETE` | `/api/oidc/identity` | Unlinks the caller's provider. Returns `204` | Session and CSRF |
| `DELETE` | `/api/users/{id}/oidc` | An administrator unlinks a user's provider. Returns `204`. Audited | Administrator and CSRF |

When OIDC is off, the other OIDC routes return `404 not_found`. An unknown provider `id` returns `404 not_found`.

`return_to` is accepted only as a same-origin path that starts with a single `/`. Anything else, including absolute URLs, `//` paths, backslashes and control characters, becomes `/`.

## Security notes

- The sign-in state, nonce and PKCE verifier are stored on the server and used once. A replayed state or code, a forged or expired state, a missing or mismatched binding cookie, and a wrong nonce are all refused.
- The accepted ID token signing algorithms are `RS256`, `ES256` and `PS256`. The list is fixed. Discovery does not widen or narrow it. Any other algorithm, including `none` and `HS256`, is refused as `token_invalid`.
- Provider error text is never shown or logged.
- Client secrets are never returned by any API and never logged.
- The binding cookie `callharbor_oidc_binding` is `HttpOnly`, `Secure` and `SameSite=Lax`.

## Docker

The Docker mount is [step 5](#5-mount-the-files-in-docker). This section covers only what that step does not:

- The image runs as UID 65532 and has no shell, so `docker compose exec` cannot list the mounted files. Check their owner and mode on the host.
- The default Compose service mounts neither file. Only the override in step 5 does.
- Use the owner and mode from step 3 for the secret file. If UID 65532 cannot read it, startup fails.
