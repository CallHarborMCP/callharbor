#!/usr/bin/env bash
# Canonical project verification: full current-build E2E by default, fast --quick opt-in.
set -Eeuo pipefail
cd "$(dirname "$0")/.."

MODE="${1:---full}"
if (( $# > 1 )) || [[ "$MODE" != --quick && "$MODE" != --full ]]; then
  echo "Usage: bash scripts/verify-local.sh [--quick|--full]" >&2
  exit 2
fi

# Quick mode runs without Docker. It sets CALLHARBOR_E2E_SKIP_BROWSER_SERVER, which
# web/playwright.config.ts reads to leave out the pinned browser container and the
# visual projects. Full mode and CI unset it, so every project runs.
if [[ "$MODE" == --quick ]]; then
  export CALLHARBOR_E2E_SKIP_BROWSER_SERVER=1
else
  unset CALLHARBOR_E2E_SKIP_BROWSER_SERVER
fi

bash -n scripts/verify-release-artifacts.sh
bash -n scripts/release-notes.sh
bash -n scripts/release-notes-test.sh
bash -n scripts/release-package.sh
bash -n scripts/release-smoke.sh
shellcheck scripts/verify-release-artifacts.sh scripts/release-notes.sh scripts/release-notes-test.sh \
  scripts/release-package.sh scripts/release-smoke.sh
bash scripts/release-notes-test.sh
actionlint .github/workflows/*.yml
sha256sum -c .agents/LOCKED_SHA256SUMS

gitleaks git --no-banner --exit-code 1 --log-opts=HEAD .
gitleaks dir --no-banner --exit-code 1 .

if [[ -f web/package.json ]]; then
  bash scripts/build-web.sh
fi

if [[ -f go.mod ]]; then
  gofiles="$(find . -type f -name '*.go' -not -path './vendor/*' -not -path './web/node_modules/*' -print0 | xargs -0 -r gofmt -l)"
  [[ -z "$gofiles" ]] || { printf 'Go formatting errors:\n%s\n' "$gofiles" >&2; exit 1; }
  go_pkgs="$(go list ./... | grep -v '/web/node_modules/')"
  go vet $go_pkgs
  golangci-lint run ./...
  gosec -quiet ./...
  govulncheck ./...
  go build $go_pkgs
  COVERAGE_MIN=80
  go test -race -count=1 -covermode=atomic -coverprofile=coverage-go.out $go_pkgs
  go_total="$(go tool cover -func=coverage-go.out | awk '/^total:/ {sub("%", "", $NF); print $NF}')"
  printf 'Go statement coverage: %s%% (minimum %s%%)\n' "$go_total" "$COVERAGE_MIN"
  awk -v got="$go_total" -v min="$COVERAGE_MIN" 'BEGIN { exit !(got + 0 >= min + 0) }' \
    || { echo "Go coverage below ${COVERAGE_MIN}%" >&2; exit 1; }
fi

if [[ -f web/package.json ]]; then
  (cd web && npm ci && npm audit && npx playwright install --with-deps chromium && npm run lint && { [[ "$(node ./node_modules/typescript7/bin/tsc --version)" == "Version 7."* ]] || { echo 'TypeScript guard failed: web typecheck/build must run TypeScript 7 (node_modules/typescript7), not the TS6 API package' >&2; exit 1; }; } && npm run typecheck && npm run test:coverage && npm run build && npx playwright test tests-e2e/appearance.spec.ts tests-e2e/oidc.spec.ts tests-e2e/calls.spec.ts tests-e2e/call-detail.spec.ts tests-e2e/profile-bootstrap.spec.ts tests-e2e/profiles.spec.ts tests-e2e/settings.spec.ts tests-e2e/admin.spec.ts tests-e2e/functional-gaps.spec.ts)
  web_total="$(node -e 'const s=require("./web/coverage/coverage-summary.json").total.statements.pct; process.stdout.write(String(s))')"
  printf 'React statement coverage: %s%% (minimum 80%%)\n' "$web_total"
fi

bash -n scripts/update-telnyx-contract.sh
bash -n scripts/e2e-compose.sh
bash -n scripts/perf-compose.sh
go vet -tags e2e ./e2e/...
golangci-lint run --build-tags e2e ./e2e/...
gosec -quiet -tags e2e ./e2e/...

if [[ "$MODE" == --full ]]; then
  # The committed Telnyx contract must be the mechanical extract of the pinned upstream spec.
  bash scripts/update-telnyx-contract.sh --check
  # Full E2E must test CURRENT production code, not a stale application image.
  bash scripts/e2e-compose.sh
  if [[ -f web/playwright.config.ts ]]; then
    (cd web && npx playwright install --with-deps chromium && npx playwright test)
  fi
  # Release-candidate exercise: a native candidate from this tree, packaged and smoke-tested
  # without any push or login. --previous is the same image, so this checks the upgrade and
  # rollback mechanics only, not a version-to-version upgrade.
  CANDIDATE_TAG="callharbor:verify-$(od -An -N6 -tx1 /dev/urandom | tr -d ' \n')"
  CANDIDATE_DIR="$(mktemp -d "${TMPDIR:-/tmp}/callharbor-candidate.XXXXXX")"
  trap 'docker image rm -f "$CANDIDATE_TAG" >/dev/null 2>&1 || true; rm -rf "$CANDIDATE_DIR"' EXIT
  docker build -t "$CANDIDATE_TAG" .
  bash scripts/release-package.sh "$CANDIDATE_TAG" "$CANDIDATE_DIR/package"
  bash scripts/release-smoke.sh "$CANDIDATE_TAG" "$CANDIDATE_DIR/package" --previous "$CANDIDATE_TAG"
fi

if [[ ! -f go.mod || ! -f web/package.json ]]; then
  echo '[callharbor] NOTE: application source is incomplete; checks do not prove product functionality'
fi
printf '[callharbor] %s verification completed\n' "$MODE"
