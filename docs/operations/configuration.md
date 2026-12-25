# Configuration reference

This page lists every setting CallHarbor reads in the Docker Compose install and says where each one goes, what it accepts and what happens when it is wrong. The install itself is in [docker.md](docker.md).

## Two files, two jobs

Settings live in two files. Each file has one job, and using the wrong one has no effect.

| File | Where it is | Read by | Holds |
| --- | --- | --- | --- |
| `.env` | The install directory: `~/callharbor` for a published release, or your checkout for a source build | Docker Compose, when it builds the container definition | The image, the key path, the backup path, the runtime file path, the host port and the data volume name ([Compose variables in .env](#compose-variables-in-env)) |
| Runtime settings file | `~/.config/callharbor/runtime.env` by default. The `CALLHARBOR_OPTIONAL_ENV_FILE` line in `.env` records its path | The CallHarbor process inside the container | Every other setting on this page |

What follows from this:

- `.env` is not passed into the container. A runtime setting written in `.env` has no effect.
- Exporting a setting in your shell, such as `export CALLHARBOR_LOG_LEVEL=debug`, does not pass it into the container either. Put runtime settings in the runtime file.
- An exported shell variable overrides `.env` for the Compose variables. For example, `CALLHARBOR_HOST_PORT=18999 docker compose config` uses port 18999. Unset the variable to go back to `.env`.
- Write each setting as `NAME=value` on its own line, with no spaces around `=`. Leave a setting out to keep its default. A blank value is treated as unset, but leaving the line out is clearer.

## Change a setting

Run these in order. Every command names its working directory and the result you should see.

1. **Go to the install directory.** Working directory: any. Command:

   ```sh
   cd ~/callharbor
   ```

   Use your checkout instead of `~/callharbor` for a source build. Expected: `ls compose.yaml .env` lists both files.

2. **Edit the file that holds the setting.** Working directory: the install directory. Choose one:

   - A runtime setting, such as `CALLHARBOR_LOG_LEVEL` or `CALLHARBOR_PUBLIC_URL`:

     ```sh
     "${EDITOR:-nano}" ~/.config/callharbor/runtime.env
     ```

     Replace the path if `CALLHARBOR_OPTIONAL_ENV_FILE` in `.env` names a different file.

   - A Compose variable, such as `CALLHARBOR_HOST_PORT`, the port on the host. For example, `CALLHARBOR_HOST_PORT=8081`:

     ```sh
     "${EDITOR:-nano}" .env
     ```

   Add or change `NAME=value` lines in that file. Do not put runtime settings in `.env`. Expected: the editor opens the file, and you save and close it.

3. **Check the Compose inputs and apply the change.** This ends calls in progress, so [check Diagnostics first](docker.md#stop-and-restart). Working directory: the install directory. Command:

   ```sh
   docker compose config --quiet && docker compose up -d
   ```

   Expected: `config --quiet` prints nothing and exits 0. `up -d` finishes without an error and shows the `callharbor` container being recreated or started. The progress lines differ between Compose versions. The container is replaced, so the service restarts briefly.

   `config --quiet` checks that the required `.env` values are set and that `compose.yaml` is valid. It does not check the values in the runtime file, or whether a host port is free.

   If `up -d` prints an error, a value in `.env` is usually the cause. For example, `address already in use` means that another process uses `CALLHARBOR_HOST_PORT`. The new container may exist without running, so the service is down and its log is empty. Correct the value that the error points to, then repeat this step.

   Compose does not replace the container when only `CALLHARBOR_MASTER_KEY_PATH` changes. The old key file stays mounted. After you change that path, run `docker compose up -d --force-recreate callharbor`. Change it only as part of a documented procedure, such as [key rotation](secrets.md#rotation).

4. **Verify the service.** Working directory: the install directory. Commands:

   ```sh
   curl -fsS http://127.0.0.1:8080/readyz
   docker compose ps
   ```

   Use the `CALLHARBOR_HOST_PORT` value in the URL if you changed it. Expected: `{"status":"ready"}`, and the `callharbor` row has a status that starts with `Up`.

   If the check fails, go to step 5. Right after a restart, the check can fail for a few seconds. Wait a few seconds and retry before you assume a value was rejected.

5. **If the check fails, read the error.** Working directory: the install directory. Command:

   ```sh
   docker compose logs --tail 20 callharbor
   ```

   A rejected runtime value stops the process at startup. Compose restarts it, `docker compose ps` shows a status that starts with `Restarting`, and the service does not answer on its port. The startup error is plain text on stderr. Its first line begins `callharbor: invalid configuration:` and names the setting and the reason. If more than one setting is wrong, each further problem is on its own line and begins with its setting name, without the prefix. In `docker compose logs`, every line also gets Compose's prefix, such as `callharbor-1  |`. For example:

   ```text
   callharbor: invalid configuration: CALLHARBOR_CALL_COST_CURRENCY: required when CALLHARBOR_MAX_CALL_COST or CALLHARBOR_CALL_COST_ESTIMATE_PER_MINUTE is set
   ```

   Fix the line in the file you edited, then repeat step 3. The restart loop ends when the value is accepted.

   Server logs other than startup errors are JSON lines on stdout. `docker compose logs callharbor` shows both.

Every runtime setting is read once, when the process starts, so every runtime change needs step 3. Call-policy defaults that an administrator sets in the web app or through the API take effect without a restart. See [admin.md](admin.md#call-policy-precedence).

## Compose variables in .env

These go in `.env`. Compose reads them to build the container definition. The first three are required and have no default. `example.env` in the release lists all six.

| Variable | Default | Meaning and rules |
| --- | --- | --- |
| `CALLHARBOR_IMAGE` | none; required | The exact image to run. Use the digest reference from the release's `example.env`, `ghcr.io/callharbormcp/callharbor@sha256:<digest>`, or the local tag from a source build, `callharbor:src-<revision>`. Version tags (`vX.Y.Z`) are immutable too. Never use `latest`. If it is empty, `docker compose config` fails with `required variable CALLHARBOR_IMAGE is missing a value`. |
| `CALLHARBOR_MASTER_KEY_PATH` | none; required | Absolute path on the host of the master key file. Compose mounts it read-only at `/run/secrets/master.key`. The install steps in [docker.md](docker.md) create the file owned by UID 65532 with mode `0400`. If the file does not exist, `docker compose up` fails with `bind source path does not exist`. See [secrets.md](secrets.md). |
| `CALLHARBOR_BACKUP_PATH` | none; required | Absolute path on the host of the backup directory. Compose mounts it at `/backups`. The directory must already exist, because Compose does not create it. If it is empty, `docker compose config` fails with `Set absolute CALLHARBOR_BACKUP_PATH in .env`. Compose accepts a relative path, so check that yours is absolute. |
| `CALLHARBOR_OPTIONAL_ENV_FILE` | `/dev/null` (no runtime file) | Absolute path of the runtime settings file, passed into the container. The install steps in [docker.md](docker.md) set it to `/home/<user>/.config/callharbor/runtime.env`, where `<user>` is your login. |
| `CALLHARBOR_HOST_PORT` | `8080` | Port on the host that maps to the container's port 8080. Change it if 8080 is in use. The port is always bound to `127.0.0.1`, never to all interfaces. |
| `CALLHARBOR_DATA_VOLUME` | `callharbor-data` | Name of the Docker volume mounted at `/data`, which holds the database and recordings. Change it only for an isolated restore or recovery. Pointing it at a different name does not move the data in the old volume. |

## Runtime settings

These go in the runtime settings file. Every setting here is optional, and the default applies when the line is absent. The bounds are checked at startup. An invalid value stops the process, and the message names the setting.

Numbers are whole numbers with no units, unless the column says otherwise.

### Server and public access

| Variable | Default | Bounds or accepted values | Example | Meaning |
| --- | --- | --- | --- | --- |
| `CALLHARBOR_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`, in any letter case | `warn` | Lowest level of server log lines to write. |
| `CALLHARBOR_SHUTDOWN_TIMEOUT` | `15s` | A duration above `0` and at most `5m` | `15s` | How long the server waits for in-flight requests and for the part that places queued calls to finish when it stops. Hangups of live calls take extra time after this, so a larger value needs a larger stop time. See [Rules across settings](#rules-across-settings). |
| `CALLHARBOR_PUBLIC_URL` | unset | An origin that uses `https`. `http` is allowed only for loopback hosts, such as `localhost`, `127.0.0.1` or `[::1]`. No path, query, fragment or user name. A lone `/` is removed. | `https://callharbor.example.com` | The public address that Telnyx, OAuth clients and browsers use to reach CallHarbor. It is stored with a lowercase host and no default port. |
| `CALLHARBOR_TRUSTED_PROXIES` | unset (no proxy trusted) | Comma-separated IP addresses or CIDR prefixes. No empty entries. No zoned addresses such as `fe80::1%eth0`. | `192.0.2.7` | Reverse proxies whose `X-Forwarded-For` header is believed when choosing the client address for rate limits and OIDC sign-in limits. |

Notes:

- `CALLHARBOR_PUBLIC_URL` must match exactly the origin that users type into the browser.
- Set `CALLHARBOR_TRUSTED_PROXIES` only to the exact address your proxy connects from. Too broad a range has two effects. If it covers client addresses, CallHarbor skips them and uses the next entry to their left, which the client wrote, so a client can choose its own rate-limit bucket. If every entry in the forwarded header is trusted, all clients share the proxy's bucket. For example, with `192.0.2.7` and `198.51.100.0/24` trusted, a request from `192.0.2.7` with `X-Forwarded-For: 203.0.113.9, 198.51.100.4` is keyed to `203.0.113.9`, which the client wrote, instead of `198.51.100.4`. Leave the variable unset if you cannot identify the proxy's address. See [OAuth and MCP behind a reverse proxy](oauth-mcp.md#behind-a-reverse-proxy).

### Calls

| Variable | Default | Bounds or accepted values | Example | Meaning |
| --- | --- | --- | --- | --- |
| `CALLHARBOR_MAX_CALL_BRIEF_BYTES` | `32768` (32 KiB) | Whole number of bytes, `1024` to `262144` | `32768` | The largest accepted call brief, in bytes. A larger brief is refused with `brief_too_large`. It is never truncated. |
| `CALLHARBOR_CALL_ALLOW_PREFIXES` | unset (any destination) | Comma-separated E.164 prefixes: a `+`, then 1 to 15 digits, the first not `0` | `+1415` | When set, a destination must start with one of these prefixes. |
| `CALLHARBOR_CALL_DENY_PREFIXES` | unset | The same format as the allow list | `+1900` | Destinations that start with one of these prefixes are never dialed. Deny wins over allow. |
| `CALLHARBOR_MAX_CONCURRENT_CALLS` | `10` | `1` to `1000` | `10` | Installation-wide limit on calls that have not ended. Queued, initiating, ringing, active and ending calls count. |
| `CALLHARBOR_USER_MAX_CONCURRENT_CALLS` | `3` | `1` to `1000` | `3` | Default limit per user on calls that have not ended. An administrator can lower it for one user but not raise it above this value. |
| `CALLHARBOR_USER_MAX_CALLS_PER_HOUR` | `30` | `1` to `10000` | `30` | Default limit per user on calls created in the last 60 minutes, whatever their status. |
| `CALLHARBOR_MAX_CALL_DURATION_SECONDS` | `7200` | `30` to `7200` | `1800` | The longest a single call may be. Calls cannot request more than this. |
| `CALLHARBOR_RING_TIMEOUT_SECONDS` | `30` | `5` to `600` | `30` | How long Telnyx rings the callee before the dial ends. It is sent to Telnyx as `timeout_secs`. `retry_on_timeout` is always off. |
| `CALLHARBOR_MAX_CALL_COST` | unset (no cost limit) | A decimal greater than `0`, with at most 12 digits before the point and 6 after | `1.50` | Per-call cost limit, in the currency set by `CALLHARBOR_CALL_COST_CURRENCY`. |
| `CALLHARBOR_CALL_COST_ESTIMATE_PER_MINUTE` | unset | A decimal greater than `0`, in the same format | `0.05` | Your rate per minute, used only to estimate cost before a dial. The estimate is the rate times the call's maximum duration, rounded up to whole minutes. It is not a provider charge, and CallHarbor has no built-in tariff. |
| `CALLHARBOR_CALL_COST_CURRENCY` | unset | Three uppercase letters, such as `USD`. The format is checked, but the code is not checked against the ISO list. Required when either cost setting is set. | `USD` | The currency for both cost settings. |

Notes:

- Limits count calls by their database state. A call that ends frees its slot at once.
- Cost settings fail closed. A cost limit with no estimate rate refuses every call with `cost_unavailable`, because its cost cannot be checked. A call whose estimate is above the limit is refused with `cost_limit_exceeded`.
- With a rate and no cost limit, each call records an estimated cost. With no rate and no cost limit, the cost is recorded as unavailable and the call is still placed.
- A currency on its own is accepted, but it has no effect without a cost setting.
- For the order in which per-user limits and administrator overrides apply, see [admin.md](admin.md#call-policy-precedence). Telnyx setup is in [calls-telnyx.md](calls-telnyx.md).

### AI endpoints

| Variable | Default | Bounds or accepted values | Example | Meaning |
| --- | --- | --- | --- | --- |
| `CALLHARBOR_AI_PRIVATE_NETWORKS` | unset (no private addresses allowed) | Comma-separated IP addresses or CIDR prefixes. IPv4 entries are `/8` or narrower. IPv6 entries are `/16` or narrower. | `10.20.0.0/16` | Non-public addresses that AI provider endpoints may reach, such as a self-hosted gateway on your private network. The list is set for the whole installation. |

Startup refuses the whole list when any entry:

- is empty, malformed or zoned (for example `fe80::1%eth0`);
- is broader than the floors above, such as `10.0.0.0/7`, `0.0.0.0/0` or `fd00::/8`;
- covers every IPv4-mapped IPv6 address. Any IPv6 entry shorter than `/96` that contains `::ffff:0:0/96` is refused, for example `::/16` or `::/80`;
- contains one of the IPv6 translation prefixes, which embed IPv4 addresses. These are `64:ff9b::/96`, `64:ff9b:1::/48`, `2002::/16`, `2001::/32`, `::/96` and `::ffff:0:0:0/96`. For example, `2001::/32` and `2002::/16` are refused.

An IPv4-mapped entry is judged by its IPv4 value. `::ffff:10.0.0.0/104` is the same as `10.0.0.0/8`, so the `/8` floor applies to it.

Notes:

- Every profile owner whom the admin policy admits can reach any address listed here. List only a gateway host or a narrow range that you control.
- Do not list loopback, link-local addresses (including the cloud metadata address `169.254.169.254`) or any address you do not control.
- No custom certificate authority is trusted for these endpoints. A private gateway needs a publicly trusted TLS certificate.
- Who may use the allowlist is an administrator decision. See [admin.md](admin.md#sharing-ai-profiles-and-private-ai-endpoints). Behaviour and the reason codes are in [ai-profiles.md](ai-profiles.md#private-provider-networks).

### Sign-in (OIDC)

| Variable | Default | Bounds or accepted values | Example | Meaning |
| --- | --- | --- | --- | --- |
| `CALLHARBOR_OIDC_CONFIG_FILE` | unset (OIDC off) | An absolute path to a readable JSON file. | `/run/config/oidc.json` | The file that lists optional OpenID Connect providers. A missing or invalid file stops startup and names the field. |

Notes:

- Without `CALLHARBOR_PUBLIC_URL`, startup is refused with `requires CALLHARBOR_PUBLIC_URL, because OIDC redirect URIs are built from it`.
- The example path is a path inside the container. The default Compose service does not mount a configuration file. The [OIDC guide's mount step](oidc.md#5-mount-the-files-in-docker) adds the override that mounts it. See [OIDC configuration](oidc.md) for the file format and the redirect URI.
- Local sign-in keeps working when OIDC is off.

### Retention and backups

| Variable | Default | Bounds or accepted values | Example | Meaning |
| --- | --- | --- | --- | --- |
| `CALLHARBOR_RECORDING_RETENTION_DEFAULT_DAYS` | `30` | `1` to `3650`, and not above the recording maximum | `30` | Recording days given to each new user. |
| `CALLHARBOR_RECORDING_RETENTION_MAX_DAYS` | `365` | `1` to `3650` | `365` | The installation maximum for recording days. |
| `CALLHARBOR_TRANSCRIPT_RETENTION_DEFAULT_DAYS` | `90` | `1` to `3650`, and not above the transcript maximum | `90` | Transcript days given to each new user. |
| `CALLHARBOR_TRANSCRIPT_RETENTION_MAX_DAYS` | `365` | `1` to `3650` | `365` | The installation maximum for transcript days. |
| `CALLHARBOR_AUDIT_RETENTION_DAYS` | `365` | `1` to `3650` | `365` | Days that audit events are kept. |
| `CALLHARBOR_RETENTION_INTERVAL` | `1h` | A duration from `1m` to `24h` | `1h` | How often the retention sweep runs. |
| `CALLHARBOR_BACKUP_RETENTION_DAYS` | `30` | `1` to `3650` | `30` | Days that finished backups are kept before they are pruned. |

Notes:

- Retention is explained in [retention.md](retention.md). Retention settings never turn recording on.
- Set `CALLHARBOR_BACKUP_RETENTION_DAYS` in the runtime file. A value in `.env` does not reach the application, so pruning uses the default of 30 days. To use a different value for one run only, pass `--retention-days N` to the `backup` command. See [backup-restore.md](backup-restore.md).

## Fixed settings

These settings are set by the image or by `compose.yaml`. Leave them alone for the Compose install. They are listed so you know what they do if you find them in a file.

| Variable | Set by | Value in the Compose install | Meaning and what goes wrong |
| --- | --- | --- | --- |
| `CALLHARBOR_LISTEN_ADDR` | The image, as `:8080` | `:8080` | The `host:port` the server listens on inside the container. The port must be 1 to 65535. The published port maps to container port 8080, so a different port here stops the host port from answering. |
| `CALLHARBOR_DATA_DIR` | The image, as `/data` | `/data`, the data volume | The data directory. It must be an absolute path that exists inside the container and is writable by UID 65532. A path that does not exist stops startup with `data directory unavailable: stat ...: no such file or directory`. A path that exists but is not the volume, such as `/tmp`, starts, but the database is then not in `callharbor-data`. |
| `CALLHARBOR_MASTER_KEY_FILE` | `compose.yaml`, as `/run/secrets/master.key` | `/run/secrets/master.key` | The file that holds the master key: the base64 text of 32 random bytes. It is read first. Because `compose.yaml` sets it, a value for it in the runtime file is overridden. If the file is missing or cannot be read, the process fails with `secrets: read master key file: ...`, and it does not fall back to `CALLHARBOR_MASTER_KEY`. See [secrets.md](secrets.md). |
| `CALLHARBOR_MASTER_KEY` | Not set | Not set | The key itself, as base64 text, used instead of a file. It is ignored whenever `CALLHARBOR_MASTER_KEY_FILE` is set and not blank. This install uses the file, so do not set this variable. Never paste the key into a settings file or onto a command line. |

## Rules across settings

- **Public URL.** Calls, remote MCP authorization and OIDC sign-in need `CALLHARBOR_PUBLIC_URL`. Without it, the log says `calls are disabled until CALLHARBOR_PUBLIC_URL is set` and `OAuth and MCP are disabled until CALLHARBOR_PUBLIC_URL is set`, and those features are off.
- **Master key for calls.** Placing calls also needs the master key. Without it, calls are unavailable, and `POST /api/v1/calls` returns `503` with `calls_unavailable`.
- **Stop time.** Docker waits for the stop time before it kills the container. The Compose file sets it with `stop_grace_period: 40s`, and the default `CALLHARBOR_SHUTDOWN_TIMEOUT` of `15s` fits within it. A shutdown timeout above `17s` no longer fits. Before you set one, raise `stop_grace_period` to cover the whole shutdown sequence, with a margin. The arithmetic is in [Stop and restart](docker.md#stop-and-restart). If the stop time is too short, Docker kills the container before live calls are hung up, and those calls can stay up at Telnyx.

  Set `stop_grace_period` in `compose.override.yaml` in the install directory, not in `compose.yaml`, because an upgrade replaces `compose.yaml`. The release does not include this file, so create it. This example covers a shutdown timeout of up to `40s`:

  ```yaml
  services:
    callharbor:
      stop_grace_period: 90s
  ```

  Then run `docker compose config --quiet && docker compose up -d` from the install directory. Check it with `docker compose config | grep stop_grace_period`. Expected: `stop_grace_period: 1m30s`, which is the 90 seconds in Compose's duration format.

## Related guides

- [docker.md](docker.md): the install, the first administrator and day-to-day operation.
- [retention.md](retention.md): what is kept and for how long.
- [calls-telnyx.md](calls-telnyx.md): Telnyx setup and calls, step by step.
- [calls-reference.md](calls-reference.md): Telnyx URLs, per-user policy, how calls end, restart reconciliation and cost.
- [oauth-mcp.md](oauth-mcp.md): remote MCP authorization and the reverse proxy.
- [oidc.md](oidc.md): OpenID Connect sign-in.
- [secrets.md](secrets.md): the master key.
- [backup-restore.md](backup-restore.md): backups, restore, upgrades and rollback.
- [../security/overview.md](../security/overview.md): the security boundaries behind these settings.
