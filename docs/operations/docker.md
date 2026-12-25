# Docker deployment

This guide covers the Docker Compose install: one nonroot CallHarbor image, one persistent data volume, and a separately operated TLS reverse proxy. Install a stable published release with the [published-release install](#clean-install-published-release). Use the [source build](#clean-install-source-build) for development and unreleased revisions. The service binds to loopback; do not publish it directly to the internet. A test-only Compose stack also exists for end-to-end tests; it is not the deployment recipe (see [compose-e2e.md](../development/compose-e2e.md)).

Related guides:

- Retention windows, sweep and the retention settings: [retention.md](retention.md)
- Backup, restore, upgrades and rollback, with the `backup` and `restore` subcommands: [backup-restore.md](backup-restore.md)
- Master key handling: [secrets.md](secrets.md)
- Every setting, its default and its limits: [configuration.md](configuration.md)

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

Keep settings that should use the default absent from the runtime file. Do not assign a blank value. The variables are listed in [configuration.md](configuration.md).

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

Calls, remote MCP clients and OIDC sign-in need a public HTTPS address. CallHarbor does not include a proxy, so put your own TLS reverse proxy on the same host, in front of `http://127.0.0.1:8080`. The Caddy and nginx files below are minimal examples. Adapt them to your proxy and certificates.

The proxy must:

- Serve a publicly trusted certificate with TLS 1.2 or later. For TLS 1.2, allow only forward-secret (ECDHE) cipher suites. TLS 1.3 is always forward-secret.
- Forward the original `Host`, path, query and body unchanged.
- Forward WebSocket upgrades. Telnyx opens the call audio stream at `wss://<your host>/telnyx/calls/{call_id}/media/{token}`.
- Keep a WebSocket open for the longest call you allow. `CALLHARBOR_MAX_CALL_DURATION_SECONDS` is 7200 (two hours) by default, which is also the maximum.

Do not expose port `8080` publicly. Compose binds it to loopback, and only the proxy's HTTPS port should be reachable from the internet. The connections that CallHarbor opens to the AI voice provider are outbound and do not pass through this proxy.

Replace `callharbor.example.com` with your host name in every step. If you changed `CALLHARBOR_HOST_PORT`, use that port instead of `8080`.

### 1. Set the public origin

Create the [first administrator](#first-administrator-and-sign-in) before you do this. Then add one line to the runtime settings file, `~/.config/callharbor/runtime.env` by default. Use the exact origin, with no path:

```text
CALLHARBOR_PUBLIC_URL=https://callharbor.example.com
```

Apply it from the install directory, `~/callharbor`, or your checkout for a source build:

```sh
docker compose config --quiet && docker compose up -d
curl -fsS http://127.0.0.1:8080/readyz
```

Expected: `{"status":"ready"}`. If `curl` fails in the first seconds, wait and run it again. If it keeps failing, see [Troubleshooting](#troubleshooting).

### 2. Configure the proxy

**Caddy** (`/etc/caddy/Caddyfile`). This example needs Caddy 2.7 or later. Check with `caddy version` first: some Debian and Ubuntu packages are older and reject the file with `unrecognized subdirective stream_close_delay`. In that case, install a current version from [Caddy's own packages](https://caddyserver.com/docs/install).

When the host name resolves to this host and ports 80 and 443 are open, Caddy obtains and renews the certificate. Its `reverse_proxy` forwards `Host` and WebSocket upgrades, replaces any `X-Forwarded-For` value that a client sent, and has no stream timeout by default. Without `stream_close_delay`, every Caddy reload would cut the audio of live calls:

```caddy
callharbor.example.com {
	reverse_proxy 127.0.0.1:8080 {
		stream_close_delay 7500s
	}
}
```

`stream_close_delay` covers reloads only. Restarting, stopping or upgrading Caddy still cuts live calls, so [check for calls in progress](#stop-and-restart) first. After a reload, calls that were already open keep the old proxy configuration until they end, for up to 7500 seconds.

**nginx** (a file that the `http` block includes, such as `/etc/nginx/conf.d/callharbor.conf`). Replace the certificate paths with yours:

```nginx
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

# The media path contains a token, so it is not written to the access log.
map $request_uri $callharbor_log {
    default                          1;
    ~^/telnyx/calls/[^/]+/media/     0;
}

server {
    listen 443 ssl;
    server_name callharbor.example.com;

    ssl_certificate     /etc/letsencrypt/live/callharbor.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/callharbor.example.com/privkey.pem;
    ssl_protocols       TLSv1.2 TLSv1.3;
    ssl_ciphers         ECDHE-ECDSA-AES128-GCM-SHA256:ECDHE-RSA-AES128-GCM-SHA256:ECDHE-ECDSA-AES256-GCM-SHA384:ECDHE-RSA-AES256-GCM-SHA384:ECDHE-ECDSA-CHACHA20-POLY1305:ECDHE-RSA-CHACHA20-POLY1305;

    access_log /var/log/nginx/callharbor.log combined if=$callharbor_log;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host $http_host;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
        proxy_read_timeout 7500s;
        proxy_send_timeout 7500s;
    }
}
```

- Without the `Upgrade` and `Connection` lines, nginx drops the WebSocket upgrade and calls have no audio.
- `X-Forwarded-For $remote_addr` replaces any value that the client sent.
- nginx's default timeout is 60 seconds without data. The 7500 seconds here are longer than the longest call.

Check the file, then reload the proxy. Run the lines for your proxy:

```sh
sudo caddy validate --config /etc/caddy/Caddyfile && sudo systemctl reload caddy
sudo nginx -t && sudo systemctl reload nginx
```

Expected: `Valid configuration` from Caddy, or `test is successful` from nginx.

### 3. Check public access

1. From a machine outside your network, check HTTPS:

   ```sh
   curl -fsS https://callharbor.example.com/readyz
   ```

   Expected: `{"status":"ready"}`. `502` means that the proxy cannot reach CallHarbor.

2. From the same machine, check that the application port is closed. Replace `PUBLIC_IP` with the host's public address:

   ```sh
   curl --max-time 5 http://PUBLIC_IP:8080/healthz
   ```

   Expected: the connection fails.

3. Open `https://callharbor.example.com` in a browser and sign in.

4. Send a WebSocket request with a made-up call and token:

   ```sh
   curl -sS --http1.1 --max-time 5 -o /dev/null -w '%{http_code}\n' \
     -H 'Connection: Upgrade' -H 'Upgrade: websocket' \
     -H 'Sec-WebSocket-Version: 13' -H "Sec-WebSocket-Key: $(openssl rand -base64 16)" \
     https://callharbor.example.com/telnyx/calls/test/media/test
   ```

   Expected: `404`, from CallHarbor, because the call does not exist. This shows only that the path reaches a server. It does **not** show that the proxy forwards the upgrade: CallHarbor returns the same `404` when the upgrade is missing. Compare your proxy file with the example, and confirm the audio with your first [test call](calls-telnyx.md).

### Keep the media token out of proxy logs

The media address contains a token for that call. CallHarbor never logs it, but a proxy can:

- **Access logs.** The nginx example skips the media path. Caddy writes no access log unless you add `log`. If you do, also add `log_skip /telnyx/calls/*/media/*` to the site. That directive needs Caddy 2.8 or later.
- **Error logs.** nginx and Caddy both write the full address when they cannot reach CallHarbor, and the settings above do not prevent it. Limit who can read proxy logs, and how long you keep them.

### HTTP Strict Transport Security

CallHarbor does not send a `Strict-Transport-Security` header, so add it at the proxy. It makes browsers refuse plain HTTP for your host. It does not replace the certificate.

Start with a short time, after HTTPS works: `header Strict-Transport-Security "max-age=300"` in the Caddy site, or `add_header Strict-Transport-Security "max-age=300" always;` in the nginx `server` block. When you are sure that HTTPS stays, raise it to `max-age=31536000`. Add `includeSubDomains` only if every subdomain serves HTTPS. Do not add `preload` unless you intend to submit the domain to the browser preload list.

### Trusted proxies

By default, CallHarbor ignores `X-Forwarded-For`. Every visitor who comes through the proxy then has the same address, and shares one limit for failed sign-ins and other rate limits. One busy or hostile client can use up those limits for everyone. A correct password still signs in when the shared sign-in limit is reached, but failed attempts then return `429`. To give each visitor a separate limit, set `CALLHARBOR_TRUSTED_PROXIES` to the exact address that the proxy's connections come from.

A proxy that runs directly on the Docker host does not appear as `127.0.0.1`. Its connections arrive from the gateway of the Compose network. Print that address from the install directory:

```sh
docker inspect "$(docker compose ps -q callharbor)" --format '{{range .NetworkSettings.Networks}}{{println .Gateway}}{{end}}'
```

Expected: one address, for example `172.18.0.1`. Confirm it: load a page through the proxy, then list the connections to CallHarbor straight away:

```sh
sudo nsenter -t "$(docker inspect -f '{{.State.Pid}}' "$(docker compose ps -q callharbor)")" -n ss -Htan '( sport = :8080 )'
```

Expected: the last column shows the same address, written like `[::ffff:172.18.0.1]:49806`. Leave out `::ffff:` and the port when you set it. If it shows a different one, for example because the proxy runs in a container, use the address shown. If you cannot tell which address belongs to the proxy, leave the setting unset.

Then add the address to the runtime settings file and apply it as in step 1:

```text
CALLHARBOR_TRUSTED_PROXIES=172.18.0.1
```

Conditions:

- Keep port `8080` bound to loopback. Anyone who can connect from a trusted address can claim to be any client. With the gateway trusted, that includes every program on this host.
- Never list a range that includes clients.
- The proxy must send bare addresses in `X-Forwarded-For`, as both examples do.
- `docker compose down` removes the network, and the gateway can change when it is created again. Check the address after each `down`.

The full rules are in [Behind a reverse proxy](oauth-mcp.md#behind-a-reverse-proxy).

## Configuration

The settings, their defaults and their limits are listed in [configuration.md](configuration.md). That page also explains which file each setting goes in, how to apply a change, and what a rejected value looks like.

Use the runtime settings file for application settings. Do not put them in `.env`.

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

The `callharbor` binary also has three data commands:

- `callharbor backup --out <dir>` writes a verified backup. See [Creating a backup](backup-restore.md#creating-a-backup).
- `callharbor restore --from <dir>` restores a backup into an empty data directory. See [Restoring](backup-restore.md#restoring).
- `callharbor rotate-key --new-key-file <path>` encrypts stored secrets and recordings again under a new master key, with the service stopped. See [Rotation](secrets.md#rotation).

Follow the linked procedures. They include the volume, key and stop steps that these commands need.

## Health checks

| Endpoint | Success | Meaning |
| --- | --- | --- |
| `GET /healthz` | `200 {"status":"ok"}` | The process is running. |
| `GET /readyz` | `200 {"status":"ready"}` | The server accepts requests. It returns `503 {"status":"unavailable"}` once shutdown has started. |

The commands are in [Check the service](#check-the-service). Neither endpoint needs a sign-in. They do not test the AI provider, Telnyx or the public address.

Point an external monitor at `/readyz` through your public address, so that it also checks the proxy and the certificate. A Docker `HEALTHCHECK` command does not work with this image, because the image has no shell and no HTTP client.

## Stop and restart

Run these from the install directory. Stopping CallHarbor ends calls that are in progress. Have an administrator open **Diagnostics** in the administration area first. **Calls in progress** counts the calls of all users. The **Calls** page shows only your own.

```sh
docker compose stop callharbor
docker compose start callharbor
curl -fsS http://127.0.0.1:8080/readyz
```

Expected: `stop` returns within 40 seconds, and `curl` prints `{"status":"ready"}`. Wait a few seconds and run `curl` again if it fails at first. The container also starts again after a host reboot, unless you stopped it yourself.

`stop` and `start` keep the settings that the container was created with. To apply a changed setting, follow [Change a setting](configuration.md#change-a-setting).

### Data and volumes

All application data is in one volume, mounted at `/data`. `docker compose stop` and `docker compose down` keep it. `docker compose down -v` and `docker volume rm` delete it permanently.

CallHarbor runs as UID 65532 and must be able to write to `/data`. The named volume is set up for that. If you replace it with a bind mount, that directory must be writable by UID 65532; this guide does not cover that setup.

### How long a stop can take

When it stops, CallHarbor finishes open requests and any call that it is placing, ends the audio of live calls, and then asks Telnyx to hang up each live call. If Docker kills the container before that, the hangups are not sent, and calls can stay connected at Telnyx.

With `T` as `CALLHARBOR_SHUTDOWN_TIMEOUT`, and `B` as the larger of `T/3` and 5 seconds, the longest stop is `T + 5 s + 3B`:

| `CALLHARBOR_SHUTDOWN_TIMEOUT` | Longest stop |
| --- | --- |
| `15s` (default) | 35 seconds |
| `5m` (maximum) | 605 seconds |

`compose.yaml` allows 40 seconds with `stop_grace_period: 40s`, which covers the default. Above `17s`, raise `stop_grace_period` first, as described in [Rules across settings](configuration.md#rules-across-settings).

## Uninstall

Run the steps from the install directory, in one shell. Steps 1 to 3 keep all data. Steps 4 and 5 delete it permanently.

1. **Take a final backup** if you may need the data again. Follow [Creating a backup](backup-restore.md#creating-a-backup), then [copy it off-host](backup-restore.md#check-and-copy-a-backup-off-host). Check that you also have an off-host copy of the master key. A backup without its key cannot be restored.

2. **Write down what belongs to this installation**, while the container still exists:

   ```sh
   DATA_VOLUME=$(docker inspect "$(docker compose ps -aq callharbor)" --format '{{range .Mounts}}{{if eq .Destination "/data"}}{{.Name}}{{end}}{{end}}')
   IMAGE=$(docker compose config --images callharbor)
   echo "data volume: $DATA_VOLUME"
   echo "image:       $IMAGE"
   grep -E '^CALLHARBOR_(MASTER_KEY_PATH|BACKUP_PATH|OPTIONAL_ENV_FILE)=' .env
   ```

   Expected: one volume name, `callharbor-data` unless you changed it or restored a backup; the image; and the paths of the key, the backups and the runtime settings file. If the volume name is empty, stop: there is no container to read it from. Run `docker compose up -d`, then repeat this step.

3. **Remove the container and its network.** This ends calls in progress, so [check Diagnostics first](#stop-and-restart). The data volume stays:

   ```sh
   docker compose down
   docker volume inspect "$DATA_VOLUME" --format '{{.Name}}'
   ```

   Expected: the volume name prints. To undo the uninstall at this point, run `docker compose up -d`.

4. **Delete the data.** This cannot be undone. Check that the name is the one from step 2:

   ```sh
   docker volume rm "$DATA_VOLUME"
   ```

   Expected: the volume name prints. Earlier restores and rollbacks can have left other volumes with the same private data. List the volumes, and remove only those that you recognize as part of this installation:

   ```sh
   docker volume ls
   ```

5. **Delete the remaining files and the image.** Keep each master key, including older keys from before a rotation, for as long as you keep any backup that needs it. Without its key, a backup cannot be restored.

   - Remove the image with `docker image rm "$IMAGE"`.
   - Delete the backup directory and the runtime settings file at the paths from step 2. If the settings path is `/dev/null`, there is no file to delete.
   - Delete the install directory and any `callharbor-*` record directories in your home directory.
   - Delete the master key files that no remaining backup needs.

   Files under `/var/lib/callharbor` need `sudo`.

6. **Close outside access.** Remove the proxy's CallHarbor site and reload the proxy. Revoke the Telnyx and AI provider keys that you created for CallHarbor.

## Troubleshooting

Start with these commands, from the install directory:

```sh
docker compose ps -a
docker compose logs --tail 30 callharbor
curl -sS http://127.0.0.1:8080/readyz
```

- **No container, or `Created`:** Docker could not start it. See [Docker cannot start the container](#docker-cannot-start-the-container).
- **`Restarting`:** CallHarbor starts and then refuses to run. See [CallHarbor keeps restarting](#callharbor-keeps-restarting).
- **`Up` and `ready`:** the service works on the host. See [Public access does not work](#public-access-does-not-work) or [Sign-in, calls and providers](#sign-in-calls-and-providers).

After each fix, run `docker compose config --quiet && docker compose up -d`, then the `curl` command again. The problem is fixed when it prints `{"status":"ready"}`.

Do not delete the data volume or create a new master key to fix a startup error. Both destroy data.

### Docker cannot start the container

`docker compose up -d` prints the error, and the container log is empty.

| Message contains | Cause | Fix |
| --- | --- | --- |
| `required variable CALLHARBOR_… is missing a value` | `.env` lacks the setting, or the file is missing. | Set the value in `.env`. If the whole file is missing on an existing installation, do not start with a fresh copy of `example.env`, because it can name the wrong data volume. Follow [Rebuild a missing `.env`](#rebuild-a-missing-env). |
| `no configuration file provided` | You are not in the install directory. | Go to the install directory and run the command again. |
| `address already in use` | Another program uses the port. Find it with `sudo ss -ltnp`. | Stop that program, or set another `CALLHARBOR_HOST_PORT` in `.env` and change the proxy to match. |
| `bind source path does not exist` | The file or directory in the message is missing. It is the master key or the backup directory. | Correct the path in `.env`. If the key is lost, restore it from your off-host copy; do not generate a new one. After you change a path, run `docker compose up -d --force-recreate callharbor`, because an existing container keeps the old path. |
| `env file … not found` | The file that `CALLHARBOR_OPTIONAL_ENV_FILE` names is missing. | Correct the path in `.env`, or restore the file. |

### Rebuild a missing `.env`

Use this when `.env` is gone but the container and its data volume still exist. The container records the values it was created with, including your runtime settings. Do not remove the container, and do not run `docker compose down` or `up`, before step 3 tells you to. The blocks need `jq`.

1. **Write the recorded values to a new `.env`.** Run this from the install directory. It changes no data. It stops if `.env` exists, or if it does not find exactly one container for this directory. It ignores restore drills:

   ```bash
   (
     set -euo pipefail
     [ ! -e .env ] || { echo 'refusing: .env already exists' >&2; exit 1; }
     LIST=$(docker ps -a --filter label=com.docker.compose.service=callharbor --filter label=com.docker.compose.oneoff=False --format '{{.ID}}|{{.Label "com.docker.compose.project"}}|{{.Label "com.docker.compose.project.working_dir"}}')
     FOUND=$(HERE="$PWD" REAL="$(pwd -P)" awk -F'|' '$2 !~ /^ch-drill-/ && ($3 == ENVIRON["HERE"] || $3 == ENVIRON["REAL"])' <<< "$LIST")
     [ "$(grep -c . <<< "$FOUND")" = 1 ] || { echo 'refusing: expected exactly one CallHarbor container for this directory' >&2; echo "$LIST" >&2; exit 1; }
     VALUES=$(docker inspect "${FOUND%%|*}" | jq -r '.[0]
       | (.Mounts | map({(.Destination): .}) | add) as $m
       | "CALLHARBOR_IMAGE=\(.Config.Image)",
         "CALLHARBOR_DATA_VOLUME=\($m["/data"].Name // "")",
         "CALLHARBOR_BACKUP_PATH=\($m["/backups"].Source // "")",
         "CALLHARBOR_MASTER_KEY_PATH=\($m["/run/secrets/master.key"].Source // "")",
         "CALLHARBOR_HOST_PORT=\(.HostConfig.PortBindings["8080/tcp"][0].HostPort // "")"')
     [ "$(grep -c '=.' <<< "$VALUES")" = 5 ] || { echo 'refusing: a value is missing' >&2; echo "$VALUES" >&2; exit 1; }
     umask 077
     printf '%s\n' "$VALUES" > .env
     cat .env
     echo "Compose project: $(cut -d'|' -f2 <<< "$FOUND")"
   )
   ```

   Expected: five lines, with the image, data volume, backup path, key path and host port, then the project name. If you installed with your own project name, run `export COMPOSE_PROJECT_NAME=<that name>` in this shell before step 3. Do not put it in `.env`, because the upgrade steps refuse it there.

   If the block refuses, it lists each CallHarbor container with its project and the directory it was started from. Go to that directory and run the block there. If your container is not in the list, keep every volume and key file, and do not start the service with a guessed volume name.

2. **Name the runtime settings file in `.env`.** This file also holds your retention limits. **If you used one, do not start the service without it: the default limits then apply, and the first start permanently deletes older data.** The container does not record the path. The install steps use `~/.config/callharbor/runtime.env`. If the file exists, add its absolute path to `.env`:

   ```text
   CALLHARBOR_OPTIONAL_ENV_FILE=/home/you/.config/callharbor/runtime.env
   ```

   If you never used a runtime settings file, add nothing. If you do not know, or the file is lost, go on to step 3. It changes nothing when a setting is missing, and it names the setting.

3. **Compare the settings, then start the service.** If the service is still running, this can end calls in progress, so [check Diagnostics first](#stop-and-restart). The block starts the service only when every setting of the old container is also in the new configuration. It prints names, never values:

   ```bash
   (
     set -euo pipefail
     CONFIG=$(docker compose config --format json)
     ID=$(docker compose ps -aq callharbor)
     [ -n "$ID" ] || { echo 'refusing: no container in this Compose project; set COMPOSE_PROJECT_NAME to the name from step 1' >&2; exit 1; }
     IMAGE_ENV=$(docker image inspect "$(docker inspect "$ID" --format '{{.Image}}')" --format '{{json .Config.Env}}')
     OLD_ENV=$(docker inspect "$ID" --format '{{json .Config.Env}}')
     CHANGED=$(jq -r --argjson old "$OLD_ENV" --argjson image "$IMAGE_ENV" '
       (.services.callharbor.environment // {} | to_entries | map("\(.key)=\(.value // "" | tostring | gsub("[$][$]"; "$"))")) as $new
       | (($old - $image - $new) + ($new - $old))[]
       | split("=")[0]' <<< "$CONFIG" | sort -u)
     if [ -n "$CHANGED" ]; then
       echo 'refusing: these settings are missing or differ from the old container:' >&2
       echo "$CHANGED" >&2
       exit 1
     fi
     docker compose up -d
     ADDR=$(docker compose port callharbor 8080)
     for _ in $(seq 1 60); do
       curl -fsS "http://$ADDR/readyz" >/dev/null 2>&1 && break
       sleep 1
     done
     curl -fsS "http://$ADDR/readyz"
   )
   ```

   Expected: `{"status":"ready"}`. Then sign in and check that your calls are there.

   If the block names settings, nothing was started or changed. Put them in the runtime settings file with their old values, name that file in `.env`, and run the block again. `docker inspect "$(docker compose ps -aq callharbor)" --format '{{range .Config.Env}}{{println .}}{{end}}'` shows the old values. They can include secrets, so do not share the output. Change a setting on purpose only after the service is back.

### CallHarbor keeps restarting

The reason is in the log, on a line that starts with `callharbor:`.

| Message contains | Cause | Fix |
| --- | --- | --- |
| `invalid configuration` | A runtime setting has a value that is not allowed. The message names it. | Correct it in the runtime settings file. See the [configuration reference](configuration.md). |
| `read master key file: permission denied` | The key file has the wrong owner or mode. | [Check the key file](secrets.md#check-the-key-file-without-printing-it). |
| `the configured master key does not match this database` | The key was rotated, and `.env` or the container still uses the old key. | Set `CALLHARBOR_MASTER_KEY_PATH` to the new key, then run `docker compose up -d --force-recreate callharbor`. Without `--force-recreate`, the old key stays mounted. |
| `an interrupted restore is present` | A restore stopped before it finished. | See [What if it fails](backup-restore.md#what-if-it-fails). |
| `.key-rotation-in-progress` | A key rotation stopped before it finished. | See [Interrupted rotation](secrets.md#interrupted-rotation). |
| `data directory … is not writable` | UID 65532 cannot write to the data volume. | Stop the service and keep the volume and the key. Correct the ownership, or [restore a backup](backup-restore.md#restoring) into a new volume. |

A wrong key is not always refused. If the key was never rotated, CallHarbor starts with any valid key, and stored provider keys then fail to decrypt. If that happens after a change to the key file or its path, put the original key back.

### Public access does not work

First check that `curl http://127.0.0.1:8080/readyz` works on the host.

| Symptom | Cause | Fix |
| --- | --- | --- |
| Certificate or connection error | DNS, the firewall or the proxy's certificate. CallHarbor is not involved. | Check that the name resolves to this host and that port 443 is open. Read the proxy's log. |
| `502` from the proxy | The proxy cannot reach CallHarbor. | Make the proxy's port match `docker compose port callharbor 8080`. A proxy in a container cannot use `127.0.0.1` to reach the host. |
| The call connects but has no audio, or audio stops after about a minute | The proxy drops the WebSocket upgrade, or closes it too early. | Compare your proxy file with [Configure the proxy](#2-configure-the-proxy). |
| A first wrong password already returns `429` | All visitors share one address, and it reached the limit of 50 failed sign-ins. A correct password still works. | Set up [Trusted proxies](#trusted-proxies). The limit clears after 15 minutes. |

Repeat [Check public access](#3-check-public-access) after a fix.

### Sign-in, calls and providers

- **One user gets `429` at sign-in:** five failed attempts lock that user name for 15 minutes. Wait, then sign in with the right password.
- **OIDC sign-in fails:** see [OIDC troubleshooting](oidc.md#troubleshooting).
- **Calls are refused or not placed:** see [Required settings](calls-telnyx.md#required-settings) and the [refusal codes](calls-telnyx.md#refusals).
- **An AI profile does not validate:** see [AI profile validation](ai-profiles.md#validation), or [ChatGPT validation and errors](ai-profiles.md#validation-and-errors).
- **An MCP client cannot connect:** see [Remote MCP authorization](oauth-mcp.md).
