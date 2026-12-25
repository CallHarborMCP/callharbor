# Remote MCP (OAuth)

This guide connects a remote MCP client, such as an AI assistant, to CallHarbor. The client signs in as one CallHarbor user, and then calls CallHarbor's tools for that user.

**Read this first:** a client that has `mcp:call` can place and stop real, paid phone calls as the user who approved it. Approve a client only if you know who runs it and you want it to place calls. A read-only client must request only `mcp:read`. You cannot remove `mcp:call` on the consent screen: **Deny** refuses the whole connection (step 4). A client that names no scopes requests both. Check the scopes a client holds in **Connected apps** (step 6).

For the protocol details, see [Remote MCP reference](oauth-mcp-reference.md).

## Verification status

- The server, the OAuth flow, the consent screen and Connected apps are tested automatically, against the running application and a local MCP client.
- **Not verified:** a connection from ChatGPT, Claude or any other hosted MCP client. Nothing in this project has connected through a hosted client's own interface.
- The ChatGPT steps in OpenAI's documentation are a public guide, not a procedure this project has tested. Read [Connect and test your plugin](https://developers.openai.com/plugins/deploy/connect-chatgpt) for its current steps, and treat its screens as unverified here.

## 1. Check the prerequisites

Confirm all of these before you start:

- CallHarbor runs behind a public HTTPS origin, for example `https://callharbor.example.com`. The origin must not have a path. A reverse proxy in front of CallHarbor must pass the MCP and OAuth requests through. See [Docker: public HTTPS](docker.md#public-https-and-wss).
- `CALLHARBOR_PUBLIC_URL` is set in the runtime settings file to that exact origin, and you have applied it. Without it, the OAuth and MCP routes are not mounted.
- You have a CallHarbor user account. The consent screen is part of the web app, so you sign in to CallHarbor there. Your account may use a password or a linked identity provider: see [OpenID Connect sign-in](oidc.md). The consent page works the same either way.
- For ChatGPT as a voice AI for calls, see [ChatGPT account sign-in](ai-profiles.md#chatgpt-account-sign-in-with-chatgpt). That is a separate connection from this MCP setup.

## 2. Check the server is reachable

Run these from a machine outside the host, against your public origin. Replace the origin with yours.

```sh
ORIGIN=https://callharbor.example.com
curl -sS -o /dev/null -w '%{http_code}\n' "$ORIGIN/healthz"
curl -sS "$ORIGIN/.well-known/oauth-protected-resource/mcp"
```

Expected results:

- The first command prints `200`.
- The second prints JSON with `"resource":"https://callharbor.example.com/mcp"`, `"authorization_servers":["https://callharbor.example.com"]` and `"scopes_supported":["mcp:read","mcp:call"]`.

Check the unauthenticated MCP request. The server must answer with a challenge:

```sh
curl -sS -D - -o /dev/null -X POST "$ORIGIN/mcp" \
  -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize"}' | grep -i '^HTTP\|^www-authenticate'
```

Expected result: the status line is `401`, and the header is:

```
www-authenticate: Bearer scope="mcp:read mcp:call", resource_metadata="https://callharbor.example.com/.well-known/oauth-protected-resource/mcp"
```

Use `POST` for this check. A `GET` to `/mcp` returns `405` with `Allow: POST, OPTIONS` and no challenge, so a client that starts with `GET` will not discover the server.

If the `401` is missing, or the metadata shows `http://` or another host, check `CALLHARBOR_PUBLIC_URL` and the proxy. See [Behind a reverse proxy](#behind-a-reverse-proxy).

## 3. Add the client

Give your client this server URL:

```
https://callharbor.example.com/mcp
```

Use the origin plus `/mcp`, not the site root.

Client setup screens differ, and this project has not checked any hosted client's interface. The client:

1. Sends the unauthenticated `POST` from step 2 and reads the challenge.
2. Reads the protected resource and authorization server metadata.
3. Identifies itself with a Client ID Metadata Document URL, or registers with CallHarbor dynamically.
4. Opens the authorization page in your browser.

Use your client's own documentation for where to enter the server URL.

## 4. Sign in and approve access

When the client opens the authorization page, your browser goes to CallHarbor.

1. If you are not signed in, sign in to CallHarbor. Use your password, or **Continue with** your identity provider if your account is linked to one. The provider's sign-in always returns to the home page, so after signing in that way, open the approval link from the client again.
2. The consent screen shows the heading **Allow app access to CallHarbor**.
3. Check which app is asking. CallHarbor never verifies the app's name, because the app supplies it. If the screen shows a **Domain**, allow the app only if you trust that domain. If it shows **Registered as** with **(unverified)**, allow it only if you started this connection yourself.
4. Read **Permissions requested**. It lists each scope the client asked for:
   - `mcp:read`: "View your calls, transcripts, recordings and profiles." It can read data and cannot start or stop calls.
   - `mcp:call`: "Place and stop phone calls on your behalf." It can start real calls, which cost money, and stop calls in progress.
5. Click **Allow** to approve, or **Deny** to refuse.

Expected result after **Allow**: the browser returns to the client with an authorization code. The client then exchanges that code for tokens. You do not see the tokens.

Expected result after **Deny**: the client receives `access_denied`, and no code is issued.

The consent screen approves or denies the whole request. It cannot remove one scope. If a client asks for `mcp:call` and you do not want it to place calls, click **Deny**. Then set the client to request only `mcp:read`, if it has that setting, and connect again. If it does not, do not connect it.

If the page says **This request has expired or was already answered. Return to the app and start again.**, go back to the client and start the connection again.

## 5. Make a read-only first call

Test with a read-only tool before you give the client any calls. Ask the client to list your AI profiles, or call `get_profiles`. This tool needs only `mcp:read`.

Expected result: the client shows the profiles you own or were granted, with non-secret fields only. Then ask it to list your calls with `list_calls`. This is also read-only.

Only after these work, place a call. The call arguments and the steps are in [Telnyx setup and calls, through MCP](calls-telnyx.md#through-mcp-make_call). Calls need a Telnyx profile, an AI profile and a configured call policy.

The scopes the client holds are fixed when you approve. If the client did not request `mcp:call`, it cannot place a call, and the tool refuses with `insufficient_scope`. To check, open **Connected apps** and read the client's scopes (step 6).

## 6. Review and revoke access

Each user sees their connected apps under **Connected apps** in the web app.

1. Sign in to CallHarbor and open **Connected apps**.
2. Find the client in the list. It shows the client's name, its scopes, the date it was connected, and when it was last used, or "Not used yet".
3. To remove access, click **Revoke access** for that client.
4. In the confirmation, click **Revoke access** again. Click **Keep access** to cancel.
5. Expected result: the notice "Access for ... was revoked. It can no longer call CallHarbor." The client disappears from the list.

**Effect of revoking.** The client's access ends at its next request. Any token it holds stops working, including its refresh token. The client must go through sign-in and approval again before it can call CallHarbor.

If the list says **No apps are connected yet.**, no client holds access.

**Administrator view.** The user list has a **Connected apps** column with a count for each user. To end one user's web sessions and connected apps together, use **Revoke sessions and app access** for that user. That button does not appear on your own account.

**When connected apps are revoked.** An administrator's password reset, and deactivating a user, revoke all of that user's connected apps, and the user's web sessions too. Users who are not administrators cannot change their own password. An administrator who resets their own password also loses their own sessions and connected apps. The client must be approved again after any of these.

## 7. Troubleshooting

| Symptom | Check | Fix |
| --- | --- | --- |
| The client cannot find the server | Step 2: `healthz` and the metadata | Check the origin, the proxy and that the URL ends in `/mcp`. |
| The metadata shows the wrong host or `http://` | `CALLHARBOR_PUBLIC_URL` in the runtime file | Set it to the exact public HTTPS origin, then apply it. |
| `GET /mcp` returns `405` | Expected | Use `POST`. The `405` is normal for `GET`. |
| The consent page does not open | The client's authorization link | Open the link from the client in the browser where you are signed in to CallHarbor. |
| The page says the request expired or was already answered | The request was already answered, or it expired after 10 minutes | Start again from the client. |
| `invalid_scope` | The client asked for a scope CallHarbor does not offer | Use a client that requests `mcp:read` and `mcp:call` only. |
| `invalid_target` | The client sent a resource other than `https://<origin>/mcp` | Check the server URL in the client. |
| `invalid_grant` on a token request | The code was used, expired, or belongs to another request | Start the sign-in again. |
| `insufficient_scope` | The client did not request the scope the tool needs. Calls need `mcp:call` | Open **Connected apps** to see the scopes. To add `mcp:call`, revoke the client, then start the connection again and click **Allow** on a request that includes it. Approval does not change the scopes of an existing grant. |
| `429` on the authorization page | More than 60 authorization requests per minute from your address | Wait a minute and try again. |
| `503 temporarily_unavailable` on registration | The server limit for registered clients is full | Try later, or ask an administrator. |
| The client can still call after revoking | **Connected apps** no longer lists the client, but calls still succeed | Revocation is checked on every request, so this should not happen. Record the client, the time and the server log line, and report it. |
| A call is refused | Calls are not configured | See [Telnyx setup and calls](calls-telnyx.md#refusals). |

Server logs may show more detail. Tokens, codes and verifiers are never logged.

## Behind a reverse proxy

A reverse proxy in front of CallHarbor must do two things.

**Set the public origin.** In `CALLHARBOR_PUBLIC_URL`, set the external `https` origin the clients use. CallHarbor never takes the origin from `Host` or `X-Forwarded-*` headers.

**Pass client addresses, safely.** Rate limits key on the client address. By default that is the TCP connection's peer, and `X-Forwarded-For` is ignored. When your proxy sits in front of CallHarbor, list the proxy's exact address in `CALLHARBOR_TRUSTED_PROXIES`:

```sh
CALLHARBOR_TRUSTED_PROXIES=192.0.2.7
```

Use the exact source address of a proxy you control. Use a comma-separated list for several proxies. Whitespace is ignored. Do not add a range that covers clients, such as `0.0.0.0/0` or `::/0`. An invalid entry, an empty entry or a zoned address (such as `fe80::1%eth0`) stops the server at startup, and the message names the variable.

- The first proxy clients reach must replace `X-Forwarded-For` with the address it received the connection from. Any further proxy appends. With more than one proxy, list every proxy's address.
- Each forwarded entry must be a bare IP address, such as `198.51.100.7`. An entry with a port is malformed, and the whole header is then ignored.
- If you cannot identify the proxy's address, leave the variable unset.

A wrong list is a security issue. If a client can reach CallHarbor directly, or the list covers client addresses, that client can choose its own rate-limit bucket. If the proxy is missing from the list, all clients share the proxy's bucket. The [proxy examples in the Docker guide](docker.md#2-configure-the-proxy) show the header setup.

Rate limits are per process and reset on restart.

After any change to the origin, the proxy or the trusted list, apply the runtime file, then repeat the checks in [step 2](#2-check-the-server-is-reachable) and read a tool as in [step 5](#5-make-a-read-only-first-call).
