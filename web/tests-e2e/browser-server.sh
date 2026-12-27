#!/usr/bin/env bash
# Starts the pinned Playwright browser server that every project connects to in full verification.
# Playwright runs it as a webServer from web/ (see playwright.config.ts).
#
# The browser runs in the Playwright image that web/tests-e2e/browser.Dockerfile
# pins, so screenshots do not depend on the host's fonts or Chromium build. The
# container runs in the foreground, under --init, so a signal sent to docker
# reaches it. The EXIT trap below is best effort: bash may not run it when the
# script is killed by a signal or SIGKILL. The backstop is --rm, which removes the
# container when it stops, and the unique per-run name, which keeps a leftover
# container from colliding with another run.
set -Eeuo pipefail
cd "$(dirname "$0")/../.."

port=4180
dockerfile="web/tests-e2e/browser.Dockerfile"

# The image is read from the Dockerfile, the one file Renovate tracks.
image_line="$(grep -E '^FROM ' "$dockerfile" | tail -n 1)"
image="${image_line#FROM }"
if [[ -z "$image" || "$image" != mcr.microsoft.com/playwright:* ]]; then
  echo "browser-server: $dockerfile must FROM a mcr.microsoft.com/playwright image" >&2
  exit 2
fi

# The image tag carries the Playwright version. A browser from another version
# does not speak the same protocol as the installed client, so refuse to start.
installed="$(cd web && node -p 'require("@playwright/test/package.json").version')"
tag="${image#mcr.microsoft.com/playwright:v}"
tag="${tag%%-*}"
if [[ "$tag" != "$installed" ]]; then
  echo "browser-server: image $image is Playwright $tag but @playwright/test is $installed; update both together" >&2
  exit 2
fi

# A unique name per run lets this script remove its own container, and no other.
name="callharbor-browser-$$-$RANDOM"
cleanup() {
  docker rm -f "$name" >/dev/null 2>&1 || true
}
trap cleanup EXIT

# The host's node_modules is mounted read-only, so the server runs the installed
# playwright-core and needs no download. Only the loopback interface is used.
# Not exec'd: the EXIT trap must run after docker returns, to remove the container.
docker run --name "$name" --network host --init --rm \
  -v "$PWD/web/node_modules:/opt/callharbor/node_modules:ro" \
  -w /opt/callharbor \
  "$image" \
  node /opt/callharbor/node_modules/playwright-core/cli.js run-server --port "$port" --host 127.0.0.1
