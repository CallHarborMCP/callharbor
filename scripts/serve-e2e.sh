#!/usr/bin/env bash
# Run the production Go binary with embedded web assets for browser E2E (Playwright webServer).
set -Eeuo pipefail
cd "$(dirname "$0")/.."

if [[ ! -f web/static/index.html ]]; then
  bash scripts/build-web.sh
fi

bin_dir="$(mktemp -d)"
# One EXIT trap removes everything this script owns. Bash keeps only one EXIT
# trap, so the removals are collected here rather than set in several places.
owned_dirs=("$bin_dir")

# The master key file's directory is removed when this script exits normally or
# on SIGTERM. Playwright sends SIGTERM because the webServer sets
# gracefulShutdown (web/playwright.config.ts). A SIGKILL cannot be trapped, so a
# key directory can survive a killed run; the config removes stale ones on the
# next run. Only a directory that web/playwright.config.ts created is removed:
# its name starts with callharbor-e2e-key- and it holds master.key, directly
# under the temp dir. Any other path is left alone.
if [[ -n "${E2E_MASTER_KEY_FILE:-}" ]]; then
  key_dir="$(dirname "$E2E_MASTER_KEY_FILE")"
  if [[ "$(basename "$E2E_MASTER_KEY_FILE")" == "master.key" \
    && "$(basename "$key_dir")" == callharbor-e2e-key-* \
    && "$(dirname "$key_dir")" == "$(dirname "$(mktemp -u)")" ]]; then
    owned_dirs+=("$key_dir")
  fi
fi

# A caller may name the data directory so other tools can seed it. The caller
# owns that directory, so it is created if missing and never removed here.
# Without it, the run gets a private temporary directory that is removed on exit.
if [[ -n "${CALLHARBOR_E2E_DATA_DIR:-}" ]]; then
  data_dir="$CALLHARBOR_E2E_DATA_DIR"
  mkdir -p "$data_dir"
else
  data_dir="$(mktemp -d)"
  owned_dirs+=("$data_dir")
fi

trap 'rm -rf "${owned_dirs[@]}"' EXIT

# Optional overrides, used by a second server beside the default one. Unset
# values keep the defaults: port 4173, public URL on that port, no master key.
# An empty E2E_PUBLIC_URL leaves CALLHARBOR_PUBLIC_URL unset, so no call worker
# starts. E2E_MASTER_KEY_FILE names a 0600 file holding a base64 32-byte key.
port="${E2E_PORT:-4173}"
public_url="${E2E_PUBLIC_URL-http://127.0.0.1:$port}"
extra_env=()
if [[ -n "${E2E_MASTER_KEY_FILE:-}" ]]; then
  extra_env+=("CALLHARBOR_MASTER_KEY_FILE=$E2E_MASTER_KEY_FILE")
fi
if [[ -n "$public_url" ]]; then
  extra_env+=("CALLHARBOR_PUBLIC_URL=$public_url")
fi
# The main server may use the test OIDC simulator. The provider file is named
# by the Playwright config, which owns its removal. Only an absolute path is
# passed, so a relative value cannot point the server elsewhere.
if [[ -n "${CALLHARBOR_E2E_OIDC_CONFIG_FILE:-}" ]]; then
  if [[ "$CALLHARBOR_E2E_OIDC_CONFIG_FILE" != /* ]]; then
    echo "CALLHARBOR_E2E_OIDC_CONFIG_FILE must be an absolute path" >&2
    exit 2
  fi
  extra_env+=("CALLHARBOR_OIDC_CONFIG_FILE=$CALLHARBOR_E2E_OIDC_CONFIG_FILE")
fi

CGO_ENABLED=0 go build -o "$bin_dir/callharbor" ./cmd/callharbor
env -u CALLHARBOR_PUBLIC_URL "${extra_env[@]}" CALLHARBOR_LISTEN_ADDR="127.0.0.1:$port" CALLHARBOR_DATA_DIR="$data_dir" "$bin_dir/callharbor"
