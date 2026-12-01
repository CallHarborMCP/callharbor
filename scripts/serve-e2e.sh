#!/usr/bin/env bash
# Run the production Go binary with embedded web assets for browser E2E (Playwright webServer).
set -Eeuo pipefail
cd "$(dirname "$0")/.."

if [[ ! -f web/static/index.html ]]; then
  bash scripts/build-web.sh
fi

bin_dir="$(mktemp -d)"
trap 'rm -rf "$bin_dir"' EXIT

# A caller may name the data directory so other tools can seed it. The caller
# owns that directory, so it is created if missing and never removed here.
# Without it, the run gets a private temporary directory that is removed on exit.
if [[ -n "${CALLHARBOR_E2E_DATA_DIR:-}" ]]; then
  data_dir="$CALLHARBOR_E2E_DATA_DIR"
  mkdir -p "$data_dir"
else
  data_dir="$(mktemp -d)"
  trap 'rm -rf "$bin_dir" "$data_dir"' EXIT
fi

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

CGO_ENABLED=0 go build -o "$bin_dir/callharbor" ./cmd/callharbor
env -u CALLHARBOR_PUBLIC_URL "${extra_env[@]}" CALLHARBOR_LISTEN_ADDR="127.0.0.1:$port" CALLHARBOR_DATA_DIR="$data_dir" "$bin_dir/callharbor"
