# Docker deployment

This guide covers the Docker Compose install: one nonroot CallHarbor image, one persistent data volume, and a separately operated TLS reverse proxy. Install a stable published release with the [published-release install](#clean-install-published-release). Use the [source build](#clean-install-source-build) for development and unreleased revisions. The service binds to loopback; do not publish it directly to the internet. A test-only Compose stack also exists for end-to-end tests; it is not the deployment recipe (see [compose-e2e.md](../development/compose-e2e.md)).

Related guides:

- Retention windows, sweep and the retention settings: [retention.md](retention.md)
- Backup, restore, upgrades and rollback, with the `backup` and `restore` subcommands: [backup-restore.md](backup-restore.md)
- Master key handling: [secrets.md](secrets.md)

## Image

The root `Dockerfile` builds a static Go binary and copies it into `gcr.io/distroless/static-debian12:nonroot`.

| Property | Value |
| --- | --- |
| Entrypoint | `/usr/local/bin/callharbor` |
| User | `nonroot:nonroot` (UID/GID 65532) |
| Exposed port | `8080/tcp` |
| Volume | `/data` |
| Environment defaults | `CALLHARBOR_LISTEN_ADDR=:8080`, `CALLHARBOR_DATA_DIR=/data` |

The distroless runtime has no shell, package manager or `id` binary. Use `docker inspect` to check the user, not `docker exec`.

## Clean install (published release)

This is the primary path: it installs a stable `vX.Y.Z` release with no Git checkout, Go, Node or local build. Do not invent a version; pick one only from the [GitHub Releases](https://github.com/CallHarborMCP/callharbor/releases) page, or open the [latest release](https://github.com/CallHarborMCP/callharbor/releases/latest). Use the [source build](#clean-install-source-build) below for development and unreleased revisions.

Prerequisites:

- A trusted Linux host (amd64 or arm64) with local rootful Docker Engine 28 or newer and the Compose plugin. Your user must run `docker` without `sudo`: `docker version --format '{{.Server.Version}}'` prints 28 or newer, and `docker compose version` prints a version.
- Bash, `curl`, `sha256sum`, OpenSSL and `sudo`. Check with `command -v bash curl sha256sum openssl sudo`.
- [GitHub CLI](https://cli.github.com/) (`gh`), current release, authenticated. The attestation check fails without it. Run `gh auth login`, or set `GH_TOKEN` for the command. Check with `gh auth status`. Do not write a token into a file.
- The security requirements in the source-build section apply here too.

Set `REL` to the release you chose. The install directory is always `callharbor`, so the Compose project name does not change between releases. Stage each release in its own directory, verify it, and copy it in only for a new install:

```bash
(
  set -euo pipefail
  REL=vX.Y.Z   # replace with a published stable release
  INSTALL="$HOME/callharbor"
  if [[ -e "$INSTALL" || -L "$INSTALL" ]]; then
    echo "$INSTALL already exists; use the upgrade steps below." >&2
    exit 1
  fi
  STAGE=$(mktemp -d "$HOME/callharbor-release.XXXXXX")/$REL
  mkdir "$STAGE" && cd "$STAGE"
  for f in compose.yaml example.env INSTALL.txt SHA256SUMS; do
    curl -fsSLO "https://github.com/CallHarborMCP/callharbor/releases/download/$REL/$f"
  done
  ATTEST=(--repo CallHarborMCP/callharbor --signer-workflow CallHarborMCP/callharbor/.github/workflows/release.yml --source-ref "refs/tags/$REL")
  gh attestation verify SHA256SUMS "${ATTEST[@]}" >/dev/null
  sha256sum -c SHA256SUMS
  IMAGE_REF=$(sed -n 's/^CALLHARBOR_IMAGE=//p' example.env)
  if [[ ! "$IMAGE_REF" =~ ^ghcr\.io/callharbormcp/callharbor@sha256:[0-9a-f]{64}$ ]]; then
    echo 'example.env does not pin a ghcr.io/callharbormcp/callharbor digest; stop.' >&2
    exit 1
  fi
  gh attestation verify "oci://$IMAGE_REF" "${ATTEST[@]}" >/dev/null
  mkdir "$INSTALL"
  cp compose.yaml example.env "$INSTALL/"
  printf 'Verified %s (%s); staged in %s\n' "$REL" "$IMAGE_REF" "$STAGE"
)
```

`gh attestation verify` checks the GitHub build provenance that the release workflow creates for each asset and for the image, pinned to this repository, the release workflow and the `$REL` tag, so the checksums and the image digest are authentic. The block stops at the first failed download, attestation, checksum or digest check, and copies nothing into `~/callharbor` unless all of them pass.

Then run `cd ~/callharbor` and, in that install directory:

```bash
(
  set -euo pipefail
  umask 077
  STATE=/var/lib/callharbor
  KEY="$STATE/master.key"
  BACKUPS="$STATE/backups"
  RUNTIME="$HOME/.config/callharbor/runtime.env"

  # Stop before touching an existing installation.
  VOLUMES=$(docker volume ls --format '{{.Name}}')
  if grep -Fqx callharbor-data <<< "$VOLUMES" || [[ -e .env || -L .env ]] ||
     sudo test -e "$STATE" || [[ -e "$RUNTIME" || -L "$RUNTIME" ]]; then
    echo 'Existing configuration or data found; use the recovery or upgrade guide.' >&2
    exit 1
  fi

  sudo install -d -o root -g root -m 0755 "$STATE"
  sudo install -d -o 65532 -g 65532 -m 0700 "$BACKUPS"
  install -d -m 0700 "$(dirname "$RUNTIME")"
  TMP=$(sudo mktemp "$STATE/.master-key.XXXXXX")
  trap 'sudo rm -f "$TMP"' EXIT
  sudo bash -c 'set -euo pipefail; umask 077; openssl rand -base64 32 > "$1"' _ "$TMP"
  sudo chown 65532:65532 "$TMP"
  sudo chmod 0400 "$TMP"
  sudo ln -T "$TMP" "$KEY"
  (set -o noclobber; : > "$RUNTIME"; cat example.env > .env)
  sed -i "s|^CALLHARBOR_MASTER_KEY_PATH=.*|CALLHARBOR_MASTER_KEY_PATH=$KEY|; s|^CALLHARBOR_BACKUP_PATH=.*|CALLHARBOR_BACKUP_PATH=$BACKUPS|; s|^CALLHARBOR_OPTIONAL_ENV_FILE=.*|CALLHARBOR_OPTIONAL_ENV_FILE=$RUNTIME|" .env
  docker compose config --quiet
  docker compose up -d   # Compose pulls the pinned image because it is not present locally
)
```

`.env` comes from the release's `example.env`, which already pins `CALLHARBOR_IMAGE` to the release digest. Nothing is built, and no tag is moved. Keep the staging directory for upgrades; the install directory is the one to run Compose from. `docker compose config --quiet` fails clearly if `CALLHARBOR_IMAGE` is empty.

If the install block stops partway, do not rerun it. It refuses to run over the files and state it already created. Read the error, fix the cause, then continue from the step that failed:

- If the download block stopped before it printed `Verified`, nothing was copied into `~/callharbor`. Fix the cause (network, `gh` login, or a failed check) and run it again. It uses a new staging directory each time.
- If `.env` exists and `docker compose up -d` failed (for example, the image pull), fix the cause, then run `docker compose config --quiet && docker compose up -d` from `~/callharbor`. Check `docker compose logs callharbor` if the container exits.
- If it stopped after `/var/lib/callharbor` was created but before `.env` was written, the block refuses reruns because that directory exists. Stop there and ask for help rather than deleting it. Do not delete a master key, or the `callharbor-data` volume, that may hold data.

Next, run the steps in [After the install](#after-the-install), in order.

## After the install

These steps are the same for the published-release and source-build installs. Run them from the install directory (`~/callharbor` for the published release). Each step is needed before the next.

### Check the service

```sh
curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:8080/readyz
```

If the first check fails, wait a few seconds and try again. Expected output: `{"status":"ok"}`, then `{"status":"ready"}`. If `/readyz` returns 503 or the commands fail, check `docker compose logs callharbor`. Other health states are listed in [Health checks](#health-checks).

### First administrator and sign-in

Create the first administrator before you open the service to the internet. The first visitor to an uninitialized instance can create the administrator. Use one of these ways to reach the wizard:

- **Browser on the host:** open `http://127.0.0.1:8080`.
- **Browser on your workstation:** open an SSH tunnel, then browse to it and keep the SSH session open:

  ```sh
  ssh -L 8080:127.0.0.1:8080 operator@host
  ```

  Then open `http://localhost:8080`.

The page shows **Create the first administrator** with these fields:

- **Username:** 1 to 64 letters, numbers, dots, underscores or hyphens.
- **Password:** 12 to 1024 characters.
- **Confirm password:** must match the password.

Click **Create administrator**. After the account is created, the page does not sign you in. It shows **Sign in to CallHarbor**. Enter the same username and password, then sign in. The setup page is not offered again after the first administrator exists.

### Back up the master key

Copy the master key file named by `CALLHARBOR_MASTER_KEY_PATH` in `.env` (by default `/var/lib/callharbor/master.key`) to a separate, access-controlled location off this host. The file is owned by UID 65532 with mode 0400, so read it with `sudo`. Compose mounts it read-only, and the image's UID 65532 must be able to read it. Do not paste it into a terminal log, a ticket or a repository. Never commit `.env` or the key, and keep `.env` mode-restricted; it holds configuration, not credentials. Without this key, stored secrets and recordings cannot be recovered. See [secrets](secrets.md) and [backup and restore](backup-restore.md).

### Public access

Keep `CALLHARBOR_PUBLIC_URL` unset until the first administrator exists and public access is firewalled to you. Then put a TLS reverse proxy in front of `http://127.0.0.1:8080`, set the public origin in the runtime settings file (`~/.config/callharbor/runtime.env` by default), and apply it. Follow [Public HTTPS and WSS](#public-https-and-wss) for the proxy, the WebSocket path and the apply command.

### Next steps

Calls are configured in the web app and started by a client:

1. [Telnyx setup and calls](calls-telnyx.md): your Telnyx account, connection and number, and validating the Telnyx profile in **AI profiles**.
2. [AI profiles](ai-profiles.md): the voice endpoint and protocol (`realtime_ws` or `live_ws`) that each call uses, set on the **AI profiles** page.
3. [Remote MCP (OAuth)](oauth-mcp.md): connect an MCP client, which can call `make_call`.
4. [API reference: placing calls](api.md#placing-calls): the same call request over REST.

The web app has no call form. The call needs a public HTTPS origin in `CALLHARBOR_PUBLIC_URL`.

## Clean install (source build)

This is the developer path for development and unreleased revisions. It builds a local image from a checkout instead of installing a published release. Use a trusted Linux host with local rootful Docker Engine 28 or newer, the Compose plugin, Git, Bash, OpenSSL, curl and `sudo`. Older Docker Engine versions can expose loopback-published ports to hosts on the same network segment. Keep public ingress closed during setup. Run from a clean checkout at the exact revision you intend to deploy. Use a shell without exported `CALLHARBOR_*` or `COMPOSE_*` settings overriding this recipe. This procedure is for a new installation only; do not rerun it to upgrade or recover an existing deployment.

```bash
(
  set -euo pipefail
  umask 077
  STATE=/var/lib/callharbor
  KEY="$STATE/master.key"
  BACKUPS="$STATE/backups"
  RUNTIME="$HOME/.config/callharbor/runtime.env"
  TAG="callharbor:src-$(git rev-parse HEAD)"

  # Stop before touching an existing installation or moving an existing tag.
  VOLUMES=$(docker volume ls --format '{{.Name}}')
  if grep -Fqx callharbor-data <<< "$VOLUMES" || [[ -e .env || -L .env ]] ||
     sudo test -e "$STATE" || [[ -e "$RUNTIME" || -L "$RUNTIME" ]]; then
    echo 'Existing configuration or data found; use the recovery or upgrade guide.' >&2
    exit 1
  fi
  if ! docker image inspect "$TAG" >/dev/null 2>&1; then
    docker build -t "$TAG" .
  fi

  sudo install -d -o root -g root -m 0755 "$STATE"
  sudo install -d -o 65532 -g 65532 -m 0700 "$BACKUPS"
  install -d -m 0700 "$(dirname "$RUNTIME")"
  TMP=$(sudo mktemp "$STATE/.master-key.XXXXXX")
  trap 'sudo rm -f "$TMP"' EXIT
  sudo bash -c 'set -euo pipefail; umask 077; openssl rand -base64 32 > "$1"' _ "$TMP"
  sudo chown 65532:65532 "$TMP"
  sudo chmod 0400 "$TMP"
  sudo ln -T "$TMP" "$KEY"
  (set -o noclobber; : > "$RUNTIME"; cat example.env > .env)
  sed -i "s|^CALLHARBOR_IMAGE=.*|CALLHARBOR_IMAGE=$TAG|; s|^CALLHARBOR_MASTER_KEY_PATH=.*|CALLHARBOR_MASTER_KEY_PATH=$KEY|; s|^CALLHARBOR_BACKUP_PATH=.*|CALLHARBOR_BACKUP_PATH=$BACKUPS|; s|^CALLHARBOR_OPTIONAL_ENV_FILE=.*|CALLHARBOR_OPTIONAL_ENV_FILE=$RUNTIME|" .env
  docker compose config --quiet
  docker compose up -d
)
```

After the install block, continue with [After the install](#after-the-install). The steps are the same as for the published release.

The source build creates the image as `callharbor:src-<revision>` and writes that tag into `.env`. Rebuilding the same revision does not move the tag.

The install block creates the runtime settings file at `$RUNTIME` (default `~/.config/callharbor/runtime.env`) and records its path in `.env` as `CALLHARBOR_OPTIONAL_ENV_FILE`. Put application settings in that file, not in a second file or in the root `.env`.

The root `.env` is used for Compose substitutions only; Compose passes the optional application settings file into the container. Keep settings that should use defaults absent from the runtime file rather than assigning blank values.

For OIDC, see [OIDC configuration](oidc.md). Add `CALLHARBOR_OIDC_CONFIG_FILE=/run/config/oidc.json` to the runtime file and use a local Compose override to mount the protected host JSON file read-only at `/run/config/oidc.json`. If following the OIDC example's separate secret-file option, mount that secret file read-only too. The published/default Compose service does not mount arbitrary config files.

## Public HTTPS and WSS

After first-admin setup, configure a reverse proxy on the same host to terminate TLS with a publicly trusted certificate. Forward HTTP to `http://127.0.0.1:8080`, preserving the original `Host`, request path, query and body. Forward WebSocket upgrades on `/telnyx/calls/{call_id}/media/{token}` and set a timeout that permits the configured call duration. Do not route the app's upstream voice WebSocket connections through this ingress; they originate from CallHarbor. Use the same HTTPS origin in the app and external provider callback configuration.

Add `CALLHARBOR_PUBLIC_URL=https://callharbor.example.com` (replace the hostname) to the runtime env file created above, then apply and verify it before opening public ingress:

```sh
docker compose config --quiet && docker compose up -d
```

Configure the proxy for TLS 1.2 or later. For TLS 1.2, allow only forward-secret (ECDHE) cipher suites; TLS 1.3 is always forward-secret. Check your proxy's current TLS defaults and disable protocol versions older than TLS 1.2. Check `/healthz` and `/readyz` through the HTTPS proxy and sign in over HTTPS. This checks HTTPS routing, not Telnyx WSS or live call behavior. See the [Compose simulator suite](../development/compose-e2e.md) for tested TLS/WSS paths. Configure [trusted proxy addresses and forwarding](oauth-mcp.md#behind-a-reverse-proxy) only for the proxy's exact source IP/CIDR as observed by the app. If it cannot be identified, leave `CALLHARBOR_TRUSTED_PROXIES` unset. Do not expose port 8080 publicly. Proxy configuration is not bundled.

CallHarbor does not set a `Strict-Transport-Security` header; the reverse proxy is where HSTS belongs. Once HTTPS works for the public origin, have the proxy send `Strict-Transport-Security: max-age=31536000` on HTTPS responses (add `includeSubDomains` only if every subdomain serves HTTPS). Start with a short `max-age` while you confirm the setup, and do not add `preload` unless you intend to submit the domain to the browser preload list. HSTS is not a substitute for TLS or the trusted certificate above, and it has no effect on the WebSocket connections the app makes upstream.

Compose creates exactly one application data volume at `/data`; `docker compose down` preserves it, while `docker compose down -v` deletes it. The nonroot process can write to the image-created volume. A bind mount instead must be writable by UID 65532 and is not covered by this recipe. At startup the server checks that its data directory exists, is a directory and writable.

## Configuration

| Variable | Default | Meaning |
| --- | --- | --- |
| `CALLHARBOR_LISTEN_ADDR` | `:8080` | `host:port` to listen on. The port must be 1 to 65535. |
| `CALLHARBOR_DATA_DIR` | `/data` | Absolute path to the data directory. |
| `CALLHARBOR_LOG_LEVEL` | `info` | One of `debug`, `info`, `warn` or `error`. |
| `CALLHARBOR_SHUTDOWN_TIMEOUT` | `15s` | Go duration greater than 0 and at most `5m`. |
| `CALLHARBOR_PUBLIC_URL` | unset | External origin, for example `https://callharbor.example.com`. Stored in normalized form: the host is lowercased and a default port (`:443` or `:80`) is removed. Enables call workers/webhook ingress and remote MCP authorization; see `docs/operations/oauth-mcp.md`. When unset, call workers/webhook ingress and OAuth/MCP routes are not started. |
| `CALLHARBOR_OIDC_CONFIG_FILE` | unset (OIDC off) | Absolute path to an optional JSON file that lists OpenID Connect providers. Requires `CALLHARBOR_PUBLIC_URL`. A missing or invalid file stops startup and names the field. Format, redirect URI and limits: [oidc.md](oidc.md). |
| `CALLHARBOR_AI_PRIVATE_NETWORKS` | unset (no private AI endpoints) | Comma-separated IP addresses and CIDR prefixes of non-public networks that AI provider endpoints may reach, for example a self-hosted gateway on a private network. Empty entries, zoned addresses (such as `fe80::1%eth0`), malformed entries and broad entries (IPv4 wider than `/8`, IPv6 wider than `/16`, or anything covering all IPv4-mapped addresses) stop startup. The list is installation-wide: the profile owners it reaches are the ones the private endpoint policy admits (see [admin.md](admin.md#sharing-ai-profiles-and-private-ai-endpoints)). List only gateway hosts or narrow ranges you control. A private gateway needs a publicly trusted TLS certificate, because no custom CA is trusted. Behaviour and the reason codes: [ai-profiles.md](ai-profiles.md#private-provider-networks). |
| `CALLHARBOR_TRUSTED_PROXIES` | unset (no proxy trusted) | Comma-separated IP addresses and CIDR prefixes of reverse proxies whose `X-Forwarded-For` header is used to pick the client for rate limits and for OIDC sign-in limits. Invalid, empty or zoned entries stop startup. See the "Behind a reverse proxy" section of `docs/operations/oauth-mcp.md`. |

The retention settings are listed in [retention.md](retention.md#settings). They are `CALLHARBOR_RECORDING_RETENTION_DEFAULT_DAYS`, `CALLHARBOR_RECORDING_RETENTION_MAX_DAYS`, `CALLHARBOR_TRANSCRIPT_RETENTION_DEFAULT_DAYS`, `CALLHARBOR_TRANSCRIPT_RETENTION_MAX_DAYS`, `CALLHARBOR_AUDIT_RETENTION_DAYS`, `CALLHARBOR_RETENTION_INTERVAL` and `CALLHARBOR_BACKUP_RETENTION_DAYS`.

An invalid value stops the container at startup with a message that names the variable. Logs are JSON lines on stdout.

## Image selection and published releases

For a source-build upgrade (for published releases see [Published releases](#published-releases)), keep the old tag and choose a new unique tag for the revision being built. Do the steps in this order. The rollback record must be saved while the old revision is checked out: after the checkout, the `compose.yaml` in the checkout is the new one.

1. With the old revision still checked out, stop the service and take the offline backup ([offline form](backup-restore.md#offline-with-the-server-stopped)). Then save the rollback record as described in the "Source build" paragraph at the end of [Rollback](backup-restore.md#rollback). Do not start the service again before step 3.
2. Check out the new revision and build it. The service stays stopped during the build, so the build is part of the downtime:

```bash
(
  set -euo pipefail
  NEW_REV=vX.Y.Z   # replace with the tag or commit you are installing
  git fetch --tags origin
  if ! git diff --quiet HEAD -- compose.yaml; then echo 'compose.yaml in this checkout is modified (an earlier rollback may have left it); see the paragraph below the block. Not built.' >&2; exit 1; fi
  git switch --detach "$NEW_REV"
  NEW_TAG="callharbor:src-$(git rev-parse HEAD)"
  if grep -qF "$NEW_TAG" .env; then echo 'This revision is already installed; stop.' >&2; exit 1; fi
  docker build -t "$NEW_TAG" .
  printf '\nNew image: %s\n' "$NEW_TAG"
)
```

If the block stops because an earlier rollback left a changed `compose.yaml`, save a copy outside the checkout (for example `cp compose.yaml "$(mktemp "$HOME/compose.yaml.XXXXXX")"`), run `git restore compose.yaml`, and run the block again.

3. Start the new image. The block writes `upgrade-started` into the record first, so the record can then be used only for a rollback:

```bash
(
  set -euo pipefail
  RECORD=/absolute/path/to/callharbor-rollback-record.XXXXXX   # the record from step 1
  NEW_TAG=callharbor:src-REVISION   # the image printed by step 2
  if [[ ! -s "$RECORD/backup-name" || ! -f "$RECORD/.env" || ! -f "$RECORD/compose.yaml" ]]; then echo "Record $RECORD is incomplete; stop." >&2; exit 1; fi
  docker image inspect "$NEW_TAG" >/dev/null
  if grep -qF "$NEW_TAG" "$RECORD/.env"; then echo "Record $RECORD already names $NEW_TAG; use the record of the old revision. Not started." >&2; exit 1; fi
  # Check the effective image on a copy first, so a refusal leaves .env unchanged.
  TMP_ENV=$(mktemp .env.XXXXXX)
  cp -p .env "$TMP_ENV"
  sed -i "s|^CALLHARBOR_IMAGE=.*|CALLHARBOR_IMAGE=$NEW_TAG|" "$TMP_ENV"
  EFFECTIVE_IMAGE=$(docker compose --env-file "$TMP_ENV" config --images callharbor)
  if ! grep -Fqx "$NEW_TAG" <<< "$EFFECTIVE_IMAGE"; then rm -f "$TMP_ENV"; echo 'Compose would not start the new image; check .env, exported variables and compose.override.yaml. Not started.' >&2; exit 1; fi
  mv "$TMP_ENV" .env
  : > "$RECORD/upgrade-started"
  docker compose up -d
)
```

Then check `/readyz` and sign in locally before you reopen ingress.

To roll back, follow [Rollback](backup-restore.md#rollback): restore the backup into a new volume, and keep the upgraded volume. Do not run the old tag on the upgraded volume.

### Published releases

Release images are at `ghcr.io/callharbormcp/callharbor`. Each release has an annotated `vX.Y.Z` git tag, a GitHub Release with four installation assets (`compose.yaml`, `example.env`, `INSTALL.txt`, `SHA256SUMS`) and a `release-provenance.intoto.jsonl` file carrying their Sigstore build provenance, and the image is published for `linux/amd64` and `linux/arm64` with GitHub artifact attestations. For releases with the provenance file, download it alongside the installation assets and add `--bundle release-provenance.intoto.jsonl` to the file attestation command to verify from the published bundle. The image verification is unchanged. The publication contract is [`.agents/RELEASE_QUALITY.md`](../../.agents/RELEASE_QUALITY.md). To install one, see the [published-release install](#clean-install-published-release).

Choose a version:

- Pin the digest (`ghcr.io/callharbormcp/callharbor@sha256:<digest>`) from the release's `example.env` or release notes. This is the recommended form.
- Version tags (`vX.Y.Z`) are immutable. Do not use `latest`; it is not a version pin.
- Nothing updates automatically. Compose pulls an image only when that exact reference is missing locally, and it never refreshes an existing one.

To upgrade an installed published release, follow [Upgrades](backup-restore.md#upgrades), and choose a release newer than the installed one; the upgrade does not downgrade. To roll back, follow [Rollback](backup-restore.md#rollback).

## Subcommands

The same binary has three subcommands for data management and key rotation. Use `docker compose exec callharbor` for an online backup, or stop the service and use `docker compose run --rm --no-deps callharbor` for offline backup or restore. See [backup and restore](backup-restore.md) for the required volume and recovery procedures.

- `callharbor backup --out <dir>` writes a verified backup into `<dir>`. The directory must be outside `CALLHARBOR_DATA_DIR`.
- `callharbor restore --from <dir>` restores a backup into an empty data directory.
- `callharbor rotate-key --new-key-file <path>` re-encrypts secrets and recordings under a new master key. It runs offline and only while the service is stopped.

They are described in [backup-restore.md](backup-restore.md), and rotation in [secrets.md](secrets.md#rotation). Without arguments, the server runs as before.

## Health checks

| Endpoint | Success | Meaning |
| --- | --- | --- |
| `GET /healthz` | `200 {"status":"ok"}` | The process is alive. |
| `GET /readyz` | `200 {"status":"ready"}` | The server accepts requests. It returns `503 {"status":"unavailable"}` once shutdown has started. |

The commands to run are in [After the install](#check-the-service). Both responses have `Cache-Control: no-store`. Every response sets `Content-Security-Policy`, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY` and `Referrer-Policy: no-referrer`.

The image is distroless and contains no shell, so a Docker `HEALTHCHECK` or `--health-cmd` that runs commands inside the container cannot use these endpoints as-is. Use an external monitor that calls the endpoints over HTTP.

## Stop and restart

```sh
docker compose stop callharbor
docker compose start callharbor
```

On `SIGTERM`, the server sets `/readyz` to unavailable, stops accepting new connections and waits up to `CALLHARBOR_SHUTDOWN_TIMEOUT` for in-flight requests. It then exits.

When calls are enabled, shutdown can take longer than the drain. It also ends every live call leg at Telnyx. The worst-case sequence is:

1. Drain HTTP and the dial worker, up to `T` (`CALLHARBOR_SHUTDOWN_TIMEOUT`).
2. If the worker is still dialing at `T`, wait up to 5 s more for it to stop.
3. Wait up to `B` for media sessions to finish.
4. Wait up to `B` for orphan hangups started by webhooks to finish.
5. Hang up every live leg, within a budget of `B`.

Here `B = max(T/3, 5 s)`. The worst case is `T + 5 s + 3B`. At the default `T = 15s`, `B = 5s`, so the sum is 35 s. At the maximum `T = 5m`, `B = 100s`, so the sum is 605 s.

Docker's default stop timeout is 10 s, which is shorter than the sum. If Docker sends `SIGKILL` first, the hangups are never sent and live legs can stay up at Telnyx. Set the stop timeout to at least the sum, with a margin. At the default, the root `compose.yaml` sets `stop_grace_period: 40s`, which covers the 35 s sum, so `docker compose stop callharbor` uses it. If you stop the container with raw `docker stop`, pass `--time 40`. Raise the value if the host is slow to exit.

Data stays in the named volume. `docker rm` removes the container, not the volume. Removing the volume with `docker volume rm callharbor-data` deletes all stored data.

## Uninstall

Run these from the install directory (the directory that contains `compose.yaml` and `.env`: the release asset directory or the source checkout). The volume name is `CALLHARBOR_DATA_VOLUME` in `.env` (default `callharbor-data`).

1. Take a backup first if you may need the data later. Use the [backup procedure](backup-restore.md#creating-a-backup) while the service is still running, or keep an existing backup. Store it outside the host you are removing.
2. Stop and remove the containers and network. This keeps the data volume:

   ```sh
   docker compose down
   ```

3. Delete the data only when you are sure it is no longer needed. This is irreversible, so confirm the volume name first:

   ```sh
   docker volume rm "$(sed -n 's/^CALLHARBOR_DATA_VOLUME=//p' .env)"
   ```

4. Remove the local image (`CALLHARBOR_IMAGE` in `.env`; a pulled digest or a source-build tag). Do this only after you no longer need rollback to it:

   ```sh
   docker image rm "$(sed -n 's/^CALLHARBOR_IMAGE=//p' .env)"
   ```

5. Remove the master key, the runtime settings file and `.env` only when you have a verified backup and separately stored copy of the key. Losing the key makes encrypted secrets and recordings unrecoverable. The paths are `CALLHARBOR_MASTER_KEY_PATH`, `CALLHARBOR_OPTIONAL_ENV_FILE` and `.env` in the install directory.

Removing the checkout does not remove the volume or the key; delete those explicitly with the steps above.

## Troubleshooting

- **Container exits right away with `data directory ... is not writable`:** the volume or bind mount is not writable by UID 65532. Do not remove/recreate a volume containing data. Stop the service, preserve the original volume and key, and investigate permissions or restore into a separate new volume.
- **Container exits with `invalid configuration`:** one of the `CALLHARBOR_*` variables is invalid. The message names it.
- **`/readyz` returns 503:** the server is shutting down or failed readiness. Check `docker compose logs callharbor`.
- **Port already in use:** another process uses `CALLHARBOR_HOST_PORT`; change it in `.env`, for example to `18080`. The service stays bound to loopback.

The test Caddy stack is used by automated tests for TLS and protocol coverage; it is not an operator proxy configuration. Operators must adapt their own standard proxy's certificate, forwarding and WebSocket settings and verify the source address observed by the app before enabling trusted-proxy settings.
