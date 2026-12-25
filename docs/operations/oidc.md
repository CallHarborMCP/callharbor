# OpenID Connect sign-in (optional)

CallHarbor can accept standard OpenID Connect (OIDC) sign-in alongside its local username and password accounts. It is off unless you provide a provider file. Local sign-in, bootstrap and every existing account keep working whether or not OIDC is configured. No specific identity provider is required.

## Status and test scope

- The flow is tested end to end against an independent OIDC simulator, `internal/oidcsim`, run by `scripts/oidcsim`. The simulator is test tooling, not a production identity provider. Its discovery, JWKS, token and signature behavior is written to the OIDC specification, but it is not a provider product.
- Tests run the real CallHarbor app over HTTP with SQLite, and drive the simulator's sign-in form in a real browser (Playwright).
- **No real identity provider has been verified.** That includes PocketID and any hosted service. Do not assume a provider works because the simulator does. Check it in your own environment before relying on it.
- The relying party uses `github.com/zitadel/oidc/v3` `pkg/client/rp`, which verifies the ID token signature, issuer, audience, expiry and nonce.

## Configuration file

Set `CALLHARBOR_OIDC_CONFIG_FILE` to the absolute path of a JSON file. The file is read at startup. Unknown fields are refused, and so is any content after the JSON object. The file is limited to 64 KiB.

```json
{
  "providers": [
    {
      "id": "office",
      "display_name": "Office sign-in",
      "issuer": "https://idp.example.com",
      "client_id": "callharbor",
      "client_secret_file": "/run/secrets/callharbor-oidc-office",
      "scopes": ["openid", "profile", "email"],
      "allow_signup": false
    }
  ]
}
```

| Field | Required | Rules |
| --- | --- | --- |
| `id` | yes | Lowercase letters, digits and hyphens, 1 to 32 characters, starting with a letter or digit. Unique. It appears in URLs. |
| `display_name` | yes | 1 to 64 characters. Shown on the sign-in button. |
| `issuer` | yes | An absolute `https` URL with no userinfo, query or fragment. `http` is accepted only for loopback hosts. It must match the `iss` value the provider publishes. Each issuer may appear only once. |
| `client_id` | yes | 1 to 256 characters, no spaces. |
| `client_secret` | one of the two | The secret inline. 1 to 512 characters. Prefer the file form. |
| `client_secret_file` | one of the two | Path to a file holding the secret. One trailing newline is removed. The file must be readable by the server user. |
| `scopes` | no | Must include `openid`. Default `["openid", "profile", "email"]`. At most 10 entries of up to 64 characters. |
| `allow_signup` | no | Default `false`. See [Signup](#signup). |

Set exactly one of `client_secret` and `client_secret_file`. The file is a better choice because it keeps the secret out of the configuration. Errors name the field at fault (for example `providers[0].client_secret_file`) and never print a secret or the file path.

Up to 16 providers are allowed. Providers are listed in file order.

A configuration file requires `CALLHARBOR_PUBLIC_URL`. Without it, the server refuses to start with a message that names both variables. The public URL is also used to build redirect URIs.

## Redirect URI

Register this exact redirect URI at each provider:

```
{CALLHARBOR_PUBLIC_URL}/api/oidc/{id}/callback
```

For example, `https://callharbor.example.com/api/oidc/office/callback`. A mismatch is the most common reason sign-in fails at the provider.

## Provider requirements

Your provider must:

- Support the authorization code flow with PKCE (S256) and the `nonce` parameter.
- Publish discovery metadata at `{issuer}/.well-known/openid-configuration`, including a `jwks_uri`.
- Issue an ID token with `iss`, `sub`, `aud` (containing `client_id`), `exp`, and a `nonce` matching the request.
- Send an `iss` parameter on the callback when it supports RFC 9207 (`authorization_response_iss_parameter_supported`). If present, CallHarbor requires it to equal the configured issuer. If the provider advertises that support, CallHarbor also refuses a callback without `iss`, because such a provider always sends it.
- Give each user a stable `sub`. CallHarbor keys identities on the pair (issuer, subject), not on email.

Discovery is lazy: the server starts even when a provider is down. The first sign-in attempt contacts the provider. A failed discovery is not cached, so the next attempt retries.

## Routes

| Method | Path | Purpose | Auth |
| --- | --- | --- | --- |
| `GET` | `/api/oidc/providers` | Lists `[{"id", "display_name"}]`. Returns `[]` when OIDC is off. | Public |
| `GET` | `/api/oidc/{id}/login?return_to=` | Starts sign-in. Redirects to the provider. | Public |
| `GET` | `/api/oidc/{id}/callback` | The provider returns here. | Binding cookie |
| `POST` | `/api/oidc/{id}/link` | Starts linking a provider to the signed-in account. Body `{"password": "..."}`. Returns `{"authorization_url"}`. | Session and CSRF |
| `GET` | `/api/oidc/identity` | `{"linked": bool}` for the signed-in account. | Session |
| `DELETE` | `/api/oidc/identity` | Unlinks the caller's provider. `204`. | Session and CSRF |
| `DELETE` | `/api/users/{id}/oidc` | Administrator unlinks a user's provider. `204`. Audited. | Admin and CSRF |

When OIDC is off, `/api/oidc/providers` returns `[]`. The other OIDC routes return `404 not_found`.

## Signing in

1. The sign-in page lists configured providers as "Continue with ..." links.
2. The browser calls `/login`. CallHarbor stores a single-use state, a nonce and a PKCE verifier on the server, and sets a short-lived binding cookie (`callharbor_oidc_binding`). Only hashes of the state and binding are stored.
3. The user authenticates at the provider and returns to `/api/oidc/{id}/callback`.
4. CallHarbor consumes the state first (it works only once), checks the binding cookie, checks the RFC 9207 `iss` parameter, exchanges the code, and verifies the ID token.
5. If a CallHarbor account is linked to that (issuer, subject), CallHarbor opens a normal session for it, the same session local sign-in creates. The user lands on the page they asked for through `return_to`.
6. Linking a sign-in method from the account settings returns the user to `/settings`. The web app then moves them to `/settings/sign-in` ("Sign-in methods") and shows the result there.

`return_to` is accepted only as a same-origin relative path. Anything else, including absolute URLs, protocol-relative paths and paths containing backslashes or control characters, becomes `/`.

## Linking an existing account

Linking is a deliberate action by the signed-in user, not something that happens on sign-in:

1. The user opens Settings, under "Sign-in methods", and chooses the provider.
2. The user enters their current password. This re-authentication is required, and a wrong password is refused with `403 password_invalid`.
3. The provider sign-in completes and the identity is stored against the account.

CallHarbor never links by email address. A provider account whose email matches an existing account is not attached to it. An identity already linked to a different account cannot be linked again (`identity_in_use`). An account that already has a link cannot take a second one (`already_linked`).

## Signup

With `allow_signup: false` (the default), a provider identity that is not linked to any account is refused with `not_linked`. Accounts are then created only by an administrator.

With `allow_signup: true`, an unknown identity creates a new account:

- Role `user`. Administrator rights are never granted through sign-in.
- No password. Password sign-in is refused for that account until one is set by an administrator.
- The username is derived from the provider's preferred username, or the email local part when that is empty. It keeps only letters, digits, `.`, `_` and `-`, is capped at 48 characters, and gets a numeric suffix when it collides with an existing name. If nothing usable remains, sign-in fails with `signin_failed`.
- Signup never attaches to an existing account, even when the email matches.

Turn signup on only if you trust the provider to control who can sign in.

## Unlinking

- A user with a password can unlink their provider from Settings (`DELETE /api/oidc/identity`).
- A user whose account has no password cannot unlink, because that would lock them out. The response is `409 password_required`. An administrator must set a password for that account first.
- An administrator can unlink any user's provider with `DELETE /api/users/{id}/oidc`, for example after the provider account is lost. This is recorded in the audit log as `user.oidc_unlink` with detail `{"by":"admin"}`. A refused attempt by a non-administrator is audited as a denied `user.oidc_unlink`.
- Unlinking does not end existing sessions.

## Pending sign-in limits

Each sign-in or link start stores a pending flow until it is consumed or expires, which is 10 minutes. Two limits bound how many can be pending:

- **Per client address:** 8 pending flows from one IP address (`OIDCMaxPendingStatesPerIP`). One client hitting this limit is refused and cannot affect other clients.
- **Total:** 256 pending flows across all clients (`OIDCMaxPendingStates`).

A refused start returns `503 busy` with `Retry-After: 30`. Both limits are logged as a warning, with `scope=client` or `scope=total`, so operators can see when they are reached.

The client address is resolved the same way as the OAuth rate limits, using `CALLHARBOR_TRUSTED_PROXIES` (see `docs/operations/oauth-mcp.md`, "Behind a reverse proxy"). With the variable unset, the client is the TCP peer and `X-Forwarded-For` is ignored. When the connecting peer is a trusted proxy, the rightmost `X-Forwarded-For` entry that is not itself trusted is the client. An IPv6 client is keyed on its /64, so one host that rotates addresses within its /64 shares one allowance. The same client address keys the sign-in pending limit and the link re-auth password throttle.

Only list proxies that you control. A wrong list lets a client choose its own address and so its own allowance.

## Deactivation

Deactivating an account (`PATCH /api/users/{id}` with `active: false`) ends its sessions. Afterwards:

- Sign-in through its linked provider fails with `signin_failed`.
- Password sign-in fails as before.

## Logout

Signing out uses the existing `DELETE /api/session`. It ends the CallHarbor session only.

**Limitation: the identity provider's session is not ended.** CallHarbor does not perform RP-initiated logout. After signing out, a user who clicks "Continue with ..." may be signed in again at the provider without entering a password, and CallHarbor will sign them back in. To end the provider session as well, sign out at the provider directly.

## Security notes

- State, nonce and PKCE verifier are server-side and single-use. A replayed state, a replayed code, a forged or expired state, a missing or mismatched binding cookie, and a wrong nonce are all refused.
- RFC 9207 mix-up protection: a callback `iss` that differs from the configured issuer is refused.
- ID token signature, issuer, audience and expiry are verified by the zitadel library. CallHarbor does not implement its own token verification.
- Accepted ID token signing algorithms: **`RS256`, `ES256` and `PS256`**, pinned explicitly in CallHarbor (`oidclogin.SigningAlgorithms`). The list does not depend on the library default, and discovery's `id_token_signing_alg_values_supported` is not used to widen or narrow it. Any other algorithm is refused as `token_invalid`, including `RS512`, `HS256` (the algorithm-confusion forgery), `EdDSA`, and `none`. The pin is covered by tests with a simulator-signed `RS512` token and a forged `HS256` token.
- Provider error text is never shown to users or logged. Callback failures redirect with a fixed code: `/?oidc_error=<code>` for sign-in, `/settings?oidc_error=<code>` for linking. A state that is refused before it is consumed always goes to `/`.
- Client secrets are never returned by any API and never logged.
- The binding cookie is `HttpOnly`, `Secure` and `SameSite=Lax`, so it is sent on the provider's return redirect.

## Callback error codes

| Code | Meaning |
| --- | --- |
| `state_invalid` | State missing, forged, expired, already used, or binding cookie missing or from another flow. Sign-in errors go to `/`. |
| `provider_error` | The user denied consent, or the provider returned an error. The provider's text is not shown. |
| `token_invalid` | The ID token failed verification (signature, issuer, audience, expiry or nonce). |
| `not_linked` | The identity is unknown and signup is off. |
| `signin_failed` | The linked account is inactive. |
| `identity_in_use` | The identity is linked to another account (linking only). |
| `already_linked` | The account already has a link (linking only). |
| `unavailable` | The provider could not be reached. |

## Troubleshooting

- **The provider button is missing.** Check that `CALLHARBOR_OIDC_CONFIG_FILE` is an absolute path, that the file is valid JSON, and that the server log shows it loaded. `GET /api/oidc/providers` should list the provider.
- **Server refuses to start.** The message names the field. The most common causes are a missing `CALLHARBOR_PUBLIC_URL`, a `client_secret` and `client_secret_file` both set, and an invalid `id`.
- **A redirect or "invalid redirect" error at the provider.** The registered redirect URI does not match `{CALLHARBOR_PUBLIC_URL}/api/oidc/{id}/callback` exactly, including scheme and port.
- **`token_invalid`.** Usually a wrong `client_id`, an `iss` that does not match the configured issuer, or a clock that is badly out of sync on the server. Check the provider's discovery document.
- **`unavailable`.** The provider's discovery or token endpoint could not be reached from the server. Local sign-in still works.
- **`state_invalid` after a long pause.** The sign-in window expired. Start again from the sign-in page.

## Docker

The image runs as UID 65532 and has no shell. The provider file and the secret file must be readable by that user. Mounting them into the container has not been verified in this project; see [configuration.md](configuration.md#sign-in-oidc).
