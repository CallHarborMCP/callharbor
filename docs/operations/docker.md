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

- A trusted Linux host (amd64 or arm64) with local rootful Docker Engine 28 or newer and the Compose plugin. Docker 28 or newer matters: older Engine versions can expose loopback-published ports to hosts on the same network segment. Check with `docker version --format '{{.Server.Version}}'` (prints 28 or higher) and `docker compose version` (prints a version).
- Your login user runs `docker` without `sudo`. Check with `docker ps`: it prints a table header, not a permission error.
- Bash, `curl`, `sha256sum`, OpenSSL and `sudo`. This prints nothing when all five are present:

  ```sh
  for t in bash curl sha256sum openssl sudo; do command -v "$t" >/dev/null || echo "missing: $t"; done
  ```

- [GitHub CLI](https://cli.github.com/) (`gh`), current release, authenticated. The attestation check fails without it. Run `gh auth login`, or set `GH_TOKEN` in the environment of the command. Check with `gh auth status`, which must show a logged-in account. Do not write a token into a file.
- Run the blocks from a shell without exported `CALLHARBOR_*` or `COMPOSE_*` variables, because they override the install values. This prints `none` when there are none:

  ```sh
  env | grep -E '^(CALLHARBOR|COMPOSE)_' || echo none
  ```

- Keep public ingress closed to the internet during setup. The service listens on `127.0.0.1:8080` only, and first-admin setup happens over loopback or an SSH tunnel.
- New installation only. Do not run these blocks to upgrade or recover an existing installation; see [If an install block stops](#if-an-install-block-stops) for recovery.

### 1. Download and verify

Run this block from any directory. Set `REL` to the release you chose (replace `vX.Y.Z`). The install directory is always `callharbor`, so the Compose project name does not change between releases. The block stages each release in its own directory, verifies it, and copies it in only for a new install.

Expected result: the last line starts with `Verified vX.Y.Z`, and the three checksum lines before it end in `OK`. A failed check stops the block with a non-zero exit code.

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

### 2. Install and start

Run this block from the install directory that the first block created:

```sh
cd ~/callharbor
```

Then run the block below from `~/callharbor`. Expected result: it creates `.env`, the master key, the backup directory and the runtime settings file, prints the Compose lines for the network, volume and container, and ends with the container started, bound to `127.0.0.1:8080`.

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

### If an install block stops

Read the message the block printed. Then run the check below from any directory. It looks for data volumes by name, so it still finds them when `.env` is missing or you are in the wrong directory. If it prints `Docker did not answer`, fix Docker and run the check again. Move nothing until Docker answers.

```sh
if VOLUMES=$(docker volume ls --format '{{.Name}}') && CONTAINERS=$(docker ps -a --format '{{.Names}}'); then
  ENV_FILE=.env; [ -e .env ] || ENV_FILE="$HOME/callharbor/.env"
  NAME=$(sed -n 's/^CALLHARBOR_DATA_VOLUME=//p' "$ENV_FILE" 2>/dev/null)
  { printf '%s\n' "$VOLUMES" | grep -Fx "${NAME:-callharbor-data}"
    printf '%s\n' "$VOLUMES" | grep -E -x 'callharbor-data|ch-(restore|drill)-[0-9]{8}t[0-9]{6}z-data'; } | sort -u | sed 's/^/data volume: /'
  printf '%s\n' "$CONTAINERS" | grep -E '^(callharbor|ch-)' | sed 's/^/container: /'
else
  echo 'Docker did not answer'
fi
test -e .env && echo '.env present in this directory' || echo '.env absent in this directory'
test -e "$HOME/callharbor/.env" && echo '~/callharbor/.env present' || echo '~/callharbor/.env absent'
test -e "$HOME/callharbor/compose.yaml" && echo 'install files present in ~/callharbor'
test -e "$HOME/.config/callharbor/runtime.env" && echo 'runtime.env present'
if sudo test -e /var/lib/callharbor; then sudo ls -A /var/lib/callharbor | sed 's/^/state: /'; else echo 'no /var/lib/callharbor'; fi
```

Then find the case that matches the output.

1. **Nothing was created.** The check shows no data volume, no container, no `.env`, no `runtime.env` and no state. A download block that stopped before `Verified` leaves nothing. A source build that stopped in `docker build` leaves nothing. Fix the cause and run the block again. If `~/callharbor` already holds `compose.yaml` and `example.env` from a download that printed `Verified`, do not run block 1 again, because it refuses to run over `~/callharbor`. Continue with block 2.

2. **State was created, but CallHarbor never ran.** The check shows no data volume and no container, but `.env`, `runtime.env` or `/var/lib/callharbor` is present. Use this case only if you are sure CallHarbor has never started on this host. That means no earlier `docker compose up` succeeded, and no restore, drill or upgrade was ever run here. If you are not sure, use case 3. The master key protects no data yet. Go to the install directory (`~/callharbor` for the published release, or your checkout for a source build) and run the commands below to move the leftover files aside. Nothing is deleted. Then run the same install block again from that directory:

   ```sh
   STAMP=$(date -u +%Y%m%dT%H%M%SZ)
   if sudo test -e /var/lib/callharbor; then
     sudo mv -n /var/lib/callharbor "/var/lib/callharbor.aside.$STAMP" && echo "moved state aside: /var/lib/callharbor.aside.$STAMP"
   fi
   for f in "$HOME/.config/callharbor/runtime.env" .env; do
     if [ -e "$f" ] || [ -L "$f" ]; then
       mv -n "$f" "$f.aside.$STAMP" && echo "moved aside: $f.aside.$STAMP"
     fi
   done
   ```

3. **A data volume or container exists, or you are not sure.** Do not move anything and do not run the install block again. Keep the master key, `.env` and every volume the check lists. Restored (`ch-restore-…-data`) and drill (`ch-drill-…-data`) volumes count, as does the configured one.
   - If the block refused because an installation already exists and is working, nothing is wrong, and you should not reinstall. Confirm the service with `docker compose ps` and `curl -fsS http://127.0.0.1:8080/readyz`, using your `CALLHARBOR_HOST_PORT` if you changed it. To upgrade, follow the [upgrade steps](backup-restore.md#upgrades).
   - If the block stopped at `docker compose up`, fix the cause, then run `docker compose config --quiet && docker compose up -d` from the install directory.
   - If `.env` or the master key is missing, follow the [backup and restore](backup-restore.md) recovery guide.

## After the install

These steps are the same for the published-release and source-build installs. Run them from the install directory (`~/callharbor` for the published release).

Port `8080` is the default. If you changed `CALLHARBOR_HOST_PORT` in `.env`, use that port in every command and URL below, including the health checks, the SSH tunnel and the browser address.

### Check the service

```sh
curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:8080/readyz
```

If the first check fails, wait a few seconds and try again. Expected output: `{"status":"ok"}`, then `{"status":"ready"}`. If `/readyz` returns 503 or the commands fail, check `docker compose logs callharbor`. Other health states are listed in [Health checks](#health-checks).

### First administrator and sign-in

Create the first administrator before you open the service to the internet. The first visitor to an uninitialized instance can create the administrator, so keep public access closed until this is done. Repeat this precaution whenever you attach a new, empty data volume.

Use one of these ways to reach the wizard:

- **Browser on the host:** open `http://127.0.0.1:8080`.
- **Browser on your workstation:** open an SSH tunnel and keep the session open. Replace `operator` with your login on the host, and `host` with the host's name or address. Use the same port on both sides of `-L`:

  ```sh
  ssh -L 8080:127.0.0.1:8080 operator@host
  ```

  Then open `http://localhost:8080`.

The page shows **Create the first administrator** with these fields:

- **Username:** 1 to 64 letters, numbers, dots, underscores or hyphens.
- **Password:** 12 to 1024 characters.
- **Confirm password:** must match the password.

Click **Create administrator**. The page does not sign you in. It shows **Sign in to CallHarbor**. Enter the same username and password, then click **Sign in**. After a successful sign-in, the page shows the **Dashboard** heading and a **Recent calls** section. The navigation has buttons for **Dashboard**, **Calls**, **AI profiles**, **Connected apps**, **Settings**, **Administration** and **Sign out**. The setup page is not offered again after the first administrator exists.

### Back up the master key

Without the master key, stored secrets and recordings cannot be recovered. Copy it to another machine you control that accepts SSH logins from this host. Replace `backup-user@backup-host` with your login and that machine's name.

Run `sudo -v` first and enter your password, so the sudo prompt does not collide with the SSH password prompt in the next command. Then, on the host, from the install directory, stream the key over SSH. The copy gets a name unique to this host and time, and the remote shell refuses to overwrite an existing file. The key is never printed, and no copy is left on the host:

```sh
sudo -v
KEY=$(sed -n 's/^CALLHARBOR_MASTER_KEY_PATH=//p' .env)
KEYNAME="callharbor-master-$(hostname -s)-$(date -u +%Y%m%dT%H%M%SZ).key"
echo "copying to ~/$KEYNAME on the backup machine"
sudo cat "$KEY" | ssh backup-user@backup-host "umask 077 && set -C && cat > \"\$HOME/$KEYNAME\""
```

If the copy fails because the file already exists, run the block again. It uses a new name each time. Do not delete or edit the existing file on the backup machine.

Then check that the copy matches. Both commands run on the host. Set `KEYNAME` to the name the copy printed. The first hashes the key here. The second hashes the copy over SSH. The two SHA-256 values must be identical. An empty value or a different value means the copy failed, and you must repeat the copy command above before you rely on the backup:

```sh
KEYNAME=callharbor-master-HOST-UTC.key   # the name the copy printed
sudo sha256sum "$(sed -n 's/^CALLHARBOR_MASTER_KEY_PATH=//p' .env)" | cut -c1-64
ssh backup-user@backup-host "sha256sum \"\$HOME/$KEYNAME\" | cut -c1-64"
```

If you have no such machine, copy the file `CALLHARBOR_MASTER_KEY_PATH` names to a store you control, by a method you trust. Do not print the key, and do not leave an extra copy on this host.

Keep the copy in an access-controlled place, away from backups and from this host. Never commit `.env` or the key, and keep `.env` mode-restricted; it holds configuration, not credentials. See [secrets](secrets.md) and [backup and restore](backup-restore.md).

### Settings

Two files hold settings, and they have different jobs:

- The root `.env` in the install directory is for Compose substitutions only, such as the image, the key path and the backup path. Do not put application settings there.
- The runtime settings file (`~/.config/callharbor/runtime.env` by default; `CALLHARBOR_OPTIONAL_ENV_FILE` in `.env` records its path) is passed into the container. Put application settings there, such as `CALLHARBOR_PUBLIC_URL`, `CALLHARBOR_TRUSTED_PROXIES` or retention limits. Apply a change with `docker compose config --quiet && docker compose up -d`.

Keep settings that should use the default absent from the runtime file. Do not assign a blank value. The variables are listed in [Configuration](#configuration).

For OIDC, see [OIDC configuration](oidc.md). Add `CALLHARBOR_OIDC_CONFIG_FILE=/run/config/oidc.json` to the runtime file and use a local Compose override to mount the protected host JSON file read-only at `/run/config/oidc.json`. If following the OIDC example's separate secret-file option, mount that secret file read-only too. The published/default Compose service does not mount arbitrary config files.

### Public access

Keep `CALLHARBOR_PUBLIC_URL` unset until the first administrator exists and public access is firewalled to you. Then put a TLS reverse proxy in front of `http://127.0.0.1:8080`, set `CALLHARBOR_PUBLIC_URL` in the runtime settings file (`~/.config/callharbor/runtime.env` by default) to the exact HTTPS origin, such as `https://callharbor.example.com`, with no path, and apply it. CallHarbor does not infer this value from proxy headers, so it must be set explicitly. Follow [Public HTTPS and WSS](#public-https-and-wss) for the proxy, the WebSocket path and the apply command.

### Next steps

Calls are configured in the web app and started by a client:

1. [Telnyx setup and calls](calls-telnyx.md): your Telnyx account, connection and number, and validating the Telnyx profile in **AI profiles**.
2. [AI profiles](ai-profiles.md): the voice endpoint and protocol (`realtime_ws` or `live_ws`) that each call uses, set on the **AI profiles** page.
3. [Remote MCP (OAuth)](oauth-mcp.md): connect an MCP client, which can call `make_call`.
4. [API reference: placing calls](api.md#placing-calls): the same call request over REST.

The web app has no call form. The call needs a public HTTPS origin in `CALLHARBOR_PUBLIC_URL`.

## Clean install (source build)

This is the developer path for development and unreleased revisions. It builds a local image from a checkout instead of installing a published release. First read the prerequisites and security requirements in [Clean install (published release)](#clean-install-published-release): the host, Docker 28 or newer, no exported `CALLHARBOR_*` or `COMPOSE_*` variables, closed public ingress and a new installation only. This path also needs:

- Git.
- A clean checkout at the exact revision you intend to deploy. Clone it, then check out that revision, and run the block from the checkout:

  ```sh
  git clone https://github.com/CallHarborMCP/callharbor.git
  cd callharbor
  git checkout <revision>
  git status --short   # prints nothing
  git rev-parse HEAD
  ```

It does not need `gh` or the release assets.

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

The source build differs from the published release only in these ways:

- The image is built locally and tagged `callharbor:src-<revision>`, which the block writes into `.env` as `CALLHARBOR_IMAGE`. Rebuilding the same revision does not move the tag.
- Nothing is pulled, and `gh` and the release assets are not used.

If the block stops, see [If an install block stops](#if-an-install-block-stops). Its advice applies here, with `.env` in your checkout. After a successful install, the steps are the same as for the published release, and the [After the install](#after-the-install) section covers them.

## Public HTTPS and WSS

After first-admin setup, configure a reverse proxy on the same host to terminate TLS with a publicly trusted certificate. Forward HTTP to `http://127.0.0.1:8080`, preserving the original `Host`, request path, query and body. Forward WebSocket upgrades on `/telnyx/calls/{call_id}/media/{token}` and set a timeout that permits the configured call duration. Do not route the app's upstream voice WebSocket connections through this ingress; they originate from CallHarbor. Use the same HTTPS origin in the app and external provider callback configuration.

Add `CALLHARBOR_PUBLIC_URL=https://callharbor.example.com` (replace the hostname) to the runtime env file created above, then apply and verify it before opening public ingress. Run this from the install directory: `~/callharbor` for the published release, or your checkout for a source build:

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
