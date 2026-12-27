#!/usr/bin/env bash
# Dependency vulnerability audit: govulncheck for Go and npm audit for web/. It reads the advisory
# databases over the network and changes nothing. Run by `mise run audit`, by the scheduled
# vulnerabilities workflow, and by the release validate job before a new release is published.
# It is not part of the pull-request gate: dependency-review covers new dependencies on pull requests.
set -Eeuo pipefail
cd "$(dirname "$0")/.."

if [[ -f go.mod ]]; then
  govulncheck ./...
fi

if [[ -f web/package-lock.json ]]; then
  (cd web && npm audit)
fi

printf '[callharbor] dependency audit completed\n'
