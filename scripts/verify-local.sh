#!/usr/bin/env bash
# Canonical project verification. Stages run in order; --stage <name> runs exactly one.
#   bash scripts/verify-local.sh [--quick|--full] [--stage <name>]
# The default is --full with every full-mode stage. --quick runs the stages that need no Docker.
# required.yml runs each full-mode stage as its own `verify` matrix job. The lint stage fails when
# that matrix and FULL_STAGES differ (check_ci_matrix), so change both together.
set -Eeuo pipefail
cd "$(dirname "$0")/.."

QUICK_STAGES=(lint go-test web)
FULL_STAGES=(lint go-test web compose-e2e browser-e2e candidate)

usage() {
  echo "Usage: bash scripts/verify-local.sh [--quick|--full] [--stage <name>]" >&2
  echo "Stages: ${FULL_STAGES[*]} (--quick runs: ${QUICK_STAGES[*]})" >&2
  exit 2
}

contains() {
  local needle="$1" item
  shift
  for item in "$@"; do
    [[ "$item" == "$needle" ]] && return 0
  done
  return 1
}

MODE="--full"
MODE_GIVEN=0
STAGE=""
STAGE_GIVEN=0
while (( $# )); do
  case "$1" in
    --quick | --full)
      (( MODE_GIVEN == 0 )) || usage
      MODE="$1"
      MODE_GIVEN=1
      shift
      ;;
    --stage)
      (( $# >= 2 && STAGE_GIVEN == 0 )) || usage
      STAGE="$2"
      STAGE_GIVEN=1
      shift 2
      ;;
    *) usage ;;
  esac
done

if (( STAGE_GIVEN )); then
  contains "$STAGE" "${FULL_STAGES[@]}" || usage
  if [[ "$MODE" == --quick ]] && ! contains "$STAGE" "${QUICK_STAGES[@]}"; then
    echo "[callharbor] stage $STAGE runs only in --full mode" >&2
    exit 2
  fi
fi

# Quick mode runs without Docker. It sets CALLHARBOR_E2E_SKIP_BROWSER_SERVER, which
# web/playwright.config.ts reads to leave out the pinned browser container and the
# visual projects. Full mode and CI unset it, so every project runs.
if [[ "$MODE" == --quick ]]; then
  export CALLHARBOR_E2E_SKIP_BROWSER_SERVER=1
else
  unset CALLHARBOR_E2E_SKIP_BROWSER_SERVER
fi

# Fails unless the required.yml verify matrix lists exactly the full-mode stages, each once.
check_ci_matrix() {
  local lines matrix want
  lines="$(grep -c '^[[:space:]]*stage: \[' .github/workflows/required.yml || true)"
  [[ "$lines" == 1 ]] || { echo "required.yml must contain exactly one 'stage: [...]' line (found $lines)" >&2; exit 1; }
  matrix="$(sed -n 's/^[[:space:]]*stage: \[\(.*\)\][[:space:]]*$/\1/p' .github/workflows/required.yml | tr -d ' ' | tr ',' '\n' | sort)"
  want="$(printf '%s\n' "${FULL_STAGES[@]}" | sort)"
  # The matrix is what CI runs. A repeat there, with the same repeat in FULL_STAGES, passes the
  # sorted comparison below, so the duplicate check belongs on the matrix.
  [[ -z "$(printf '%s\n' "$matrix" | uniq -d)" ]] || { echo 'required.yml verify matrix repeats a stage' >&2; exit 1; }
  if [[ "$matrix" != "$want" ]]; then
    printf 'required.yml verify matrix differs from FULL_STAGES in verify-local.sh.\nEdit both together. Matrix stages in required.yml, then script stages:\n--- matrix\n%s\n--- script\n%s\n' "$matrix" "$want" >&2
    exit 1
  fi
}

# Builds web/static once per invocation. lint, go-test and browser-e2e each need it, and a single
# quick invocation runs lint and go-test together. A single-stage CI leg runs it once as well.
BUILT_WEB=0
build_web_once() {
  if (( BUILT_WEB == 0 )); then
    bash scripts/build-web.sh
    BUILT_WEB=1
  fi
}

# Stage lint: static checks, formatting checks, workflow analysis, secret scanning and compile-time checks.
# Every check here is non-mutating. Dependency vulnerability audits run in scripts/audit-dependencies.sh.
# build-web runs first because the Go embed of web/static needs it for go vet and go build.
stage_lint() {
  shellcheck scripts/verify-release-artifacts.sh scripts/release-notes.sh scripts/release-notes-test.sh \
    scripts/release-package.sh scripts/release-smoke.sh scripts/select-release.sh scripts/select-release-test.sh \
    scripts/audit-dependencies.sh
  bash scripts/release-notes-test.sh
  bash scripts/select-release-test.sh
  actionlint .github/workflows/*.yml
  # Lockfile drift: fails when .mise.toml changed without `mise lock`, so a locked CI install cannot break later.
  # `mise lock --check` exists from mise 2026.12.19, the minimum version (CI pins its own in the workflows). Older local mise versions lack the flag
  # and skip this check with a note, so local runs on them still work.
  lock_help="$(mise lock --help 2>/dev/null || true)"
  if grep -qE '^[[:space:]]+--check[[:space:]]' <<<"$lock_help"; then
    mise lock --check
  else
    echo "[callharbor] NOTE: mise lock --check unavailable in $(mise --version | cut -d' ' -f1); lockfile drift not checked (minimum mise version with it: 2026.12.19)" >&2
  fi
  # Offline, medium and above: zizmor exits non-zero on any finding at that level.
  zizmor --offline --min-severity medium .github/workflows/
  # shfmt finds shell files from the git index (shebang or extension). --apply-ignore makes both the
  # discovery and the check skip scripts marked `ignore = true` in .editorconfig (the ratchet).
  git ls-files -z | xargs -0 -r shfmt -f --apply-ignore | xargs -r shfmt -d --apply-ignore
  sha256sum -c .agents/LOCKED_SHA256SUMS

  gitleaks git --no-banner --exit-code 1 --log-opts=HEAD .
  gitleaks dir --no-banner --exit-code 1 .

  if [[ -f web/package.json ]]; then
    build_web_once
    # Non-mutating: --check only reports. The .prettierignore ratchet lists files not yet formatted.
    (cd web && npx --no-install prettier --check "**/*.{ts,tsx,js,mjs,css}")
  fi

  if [[ -f go.mod ]]; then
    gofiles="$(find . -type f -name '*.go' -not -path './vendor/*' -not -path './web/node_modules/*' -print0 | xargs -0 -r gofmt -l)"
    [[ -z "$gofiles" ]] || { printf 'Go formatting errors:\n%s\n' "$gofiles" >&2; exit 1; }
    go_pkgs="$(go list ./... | grep -v '/web/node_modules/')"
    go vet $go_pkgs
    golangci-lint run ./...
    gosec -quiet ./...
    go build $go_pkgs
  fi

  bash -n scripts/update-telnyx-contract.sh
  bash -n scripts/e2e-compose.sh
  bash -n scripts/perf-compose.sh
  go vet -tags e2e ./e2e/...
  golangci-lint run --build-tags e2e ./e2e/...
  # No -quiet here: gosec -quiet exits 0 on load or type errors when there are no
  # findings, so a package it cannot analyse would pass silently (#261).
  gosec -tags e2e ./e2e/...

  if [[ "$MODE" == --full ]]; then
    # The committed Telnyx contract must be the mechanical extract of the pinned upstream spec.
    bash scripts/update-telnyx-contract.sh --check
  fi
}

# Stage go-test: race-enabled Go tests with the statement coverage gate.
stage_go_test() {
  if [[ -f web/package.json ]]; then
    build_web_once
  fi

  if [[ -f go.mod ]]; then
    go_pkgs="$(go list ./... | grep -v '/web/node_modules/')"
    COVERAGE_MIN=80
    go test -race -count=1 -covermode=atomic -coverprofile=coverage-go.out $go_pkgs
    go_total="$(go tool cover -func=coverage-go.out | awk '/^total:/ {sub("%", "", $NF); print $NF}')"
    printf 'Go statement coverage: %s%% (minimum %s%%)\n' "$go_total" "$COVERAGE_MIN"
    awk -v got="$go_total" -v min="$COVERAGE_MIN" 'BEGIN { exit !(got + 0 >= min + 0) }' \
      || { echo "Go coverage below ${COVERAGE_MIN}%" >&2; exit 1; }
  fi
}

# Stage web: frontend checks and React unit coverage.
# Quick mode also runs the browser subset here. Full mode does not: browser-e2e runs the full
# Playwright suite, which contains every test of this subset (a strict superset), so running
# the subset here too would only repeat them.
stage_web() {
  if [[ -f web/package.json ]]; then
    (
      cd web
      npm ci
      npm run lint
      { [[ "$(node ./node_modules/typescript7/bin/tsc --version)" == "Version 7."* ]] || { echo 'TypeScript guard failed: web typecheck/build must run TypeScript 7 (node_modules/typescript7), not the TS6 API package' >&2; exit 1; }; }
      npm run typecheck
      npm run test:coverage
      npm run build
      if [[ "$MODE" == --quick ]]; then
        npx playwright install --with-deps chromium
        npx playwright test tests-e2e/appearance.spec.ts tests-e2e/oidc.spec.ts tests-e2e/calls.spec.ts tests-e2e/call-detail.spec.ts tests-e2e/profile-bootstrap.spec.ts tests-e2e/profiles.spec.ts tests-e2e/settings.spec.ts tests-e2e/admin.spec.ts tests-e2e/functional-gaps.spec.ts
      fi
    )
    web_total="$(node -e 'const s=require("./web/coverage/coverage-summary.json").total; process.stdout.write(s.statements.pct + " " + s.branches.pct)')"
    read -r web_statements web_branches <<<"$web_total"
    printf 'React statement coverage: %s%% (minimum 80%%), branch coverage: %s%% (not gated)\n' "$web_statements" "$web_branches"
  fi
}

# Stage compose-e2e (full only): the production image in Docker Compose with independent simulators.
stage_compose_e2e() {
  # Full E2E must test CURRENT production code, not a stale application image.
  bash scripts/e2e-compose.sh
}

# Stage browser-e2e (full only): every Playwright project, including the visual and container browser ones.
stage_browser_e2e() {
  if [[ -f web/playwright.config.ts ]]; then
    # This stage runs on its own runner, so the web dependencies are not installed yet. build_web_once
    # runs npm ci and syncs web/static, which the Playwright web servers need, before Playwright starts.
    build_web_once
    # No browser download here: every project connects to the pinned container browser (browser-server.sh).
    (cd web && npx playwright test)
  fi
}

# Stage candidate (full only): release-candidate exercise without any push to a public registry or login.
# It needs read access to the published releases (gh, GH_TOKEN in CI) to select the previous release.
# The candidate is pushed to a throwaway loopback registry, every local copy is removed, and the package is
# built from the registry digest reference. Smoke tests: (a) the digest reference, clean install; (b) the
# version-tag reference, a real upgrade from the previous published release. Each is pulled from the
# registry, because no local copy of that reference exists at that point.
# Pinned registry image index (same pinning style as HELPER in release-smoke.sh). Renovate maintains it
# through the custom manager in renovate.json. These are globals, not locals: the EXIT trap reads them after
# this function has returned.
CANDIDATE_REGISTRY_IMAGE="registry:3.1.5@sha256:b16f50434f3fc0f545c4b340b166b0d80f229c027859729bff1407396d006586"
cleanup_candidate() {
  local rc=$?
  # -v removes the anonymous volume the registry image declares (VOLUME /var/lib/registry).
  docker rm -fv "$CANDIDATE_REGISTRY" >/dev/null 2>&1 || true
  docker image rm -f "$CANDIDATE_TAG" "$CANDIDATE_REF" ${CANDIDATE_DIGEST_REF:+"$CANDIDATE_DIGEST_REF"} >/dev/null 2>&1 || true
  rm -rf "$CANDIDATE_DIR"
  exit "$rc"
}
stage_candidate() {
  local suffix port repo_digest digest
  suffix="$(od -An -N6 -tx1 /dev/urandom | tr -d ' \n')"
  CANDIDATE_TAG="callharbor:verify-$suffix"
  CANDIDATE_REGISTRY="callharbor-verify-registry-$suffix"
  CANDIDATE_DIR="$(mktemp -d "${TMPDIR:-/tmp}/callharbor-candidate.XXXXXX")"
  CANDIDATE_REF=""
  CANDIDATE_DIGEST_REF=""
  trap cleanup_candidate EXIT
  # Select the previous published release before anything is built. A failing gh stops here: the list is
  # written to a file first, so no pipe or substitution can hide the failure.
  command -v gh >/dev/null || { echo "candidate: gh is required to select the previous release" >&2; exit 1; }
  gh auth status >/dev/null 2>&1 || { echo "candidate: gh is not authenticated (run gh auth login, or set GH_TOKEN)" >&2; exit 1; }
  gh release list -R CallHarborMCP/callharbor --limit 1000 --json tagName,isDraft,isPrerelease > "$CANDIDATE_DIR/releases.json" \
    || { echo "candidate: gh release list failed" >&2; exit 1; }
  PREV_TAG="$(bash scripts/select-release.sh < "$CANDIDATE_DIR/releases.json")"
  [[ -n "$PREV_TAG" ]] || { echo "candidate: no published stable release found to upgrade from" >&2; exit 1; }
  echo "[callharbor] previous published release: $PREV_TAG"
  bash scripts/verify-release-artifacts.sh "$PREV_TAG" --output "$CANDIDATE_DIR/previous"
  port="$(python3 -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')"
  # Insecure loopback registries are allowed by Docker's default insecure-registry list (127.0.0.0/8).
  docker run -d --name "$CANDIDATE_REGISTRY" -p "127.0.0.1:$port:5000" "$CANDIDATE_REGISTRY_IMAGE" >/dev/null
  local deadline=$(( SECONDS + 60 ))
  until curl -fsS --max-time 2 "http://127.0.0.1:$port/v2/" >/dev/null 2>&1; do
    (( SECONDS < deadline )) || { echo "candidate: registry did not start on 127.0.0.1:$port" >&2; exit 1; }
    sleep 1
  done
  # Candidates report their source commit as the version. .git is not in the build context.
  docker build --build-arg "VERSION=candidate-$(git rev-parse --short=12 HEAD)" -t "$CANDIDATE_TAG" .
  CANDIDATE_REF="127.0.0.1:$port/callharbor:candidate"
  docker tag "$CANDIDATE_TAG" "$CANDIDATE_REF"
  docker push "$CANDIDATE_REF" >/dev/null
  # RepoDigests is set by the push: the registry reference with the digest the registry stored.
  repo_digest="$(docker image inspect --format '{{index .RepoDigests 0}}' "$CANDIDATE_REF")"
  digest="${repo_digest##*@}"
  [[ "$repo_digest" == "127.0.0.1:$port/callharbor@sha256:"* && "$digest" =~ ^sha256:[0-9a-f]{64}$ ]] \
    || { echo "candidate: unexpected RepoDigests entry: $repo_digest" >&2; exit 1; }
  # Remove every local copy so Compose must pull from the registry by tag and by digest.
  docker image rm -f "$CANDIDATE_TAG" "$CANDIDATE_REF" "127.0.0.1:$port/callharbor@$digest" >/dev/null 2>&1 || true
  for ref in "$CANDIDATE_TAG" "$CANDIDATE_REF"; do
    if docker image inspect "$ref" >/dev/null 2>&1; then
      echo "candidate: local copy $ref was not removed" >&2; exit 1
    fi
  done
  CANDIDATE_DIGEST_REF="127.0.0.1:$port/callharbor@$digest"
  bash scripts/release-package.sh "$CANDIDATE_DIGEST_REF" "$CANDIDATE_DIR/package"
  # (a) Clean install from the digest reference: Compose pulls the digest from the registry.
  bash scripts/release-smoke.sh "$CANDIDATE_DIGEST_REF" "$CANDIDATE_DIR/package"
  # (b) Real upgrade: the previous published release installs, then the candidate's version-tag reference
  # takes over the same volume. The tag was removed from the local daemon above, so Compose must pull it.
  if docker image inspect "$CANDIDATE_REF" >/dev/null 2>&1; then
    echo "candidate: local copy $CANDIDATE_REF exists; the upgrade would not pull it" >&2; exit 1
  fi
  bash scripts/release-smoke.sh "$CANDIDATE_REF" "$CANDIDATE_DIR/package" --previous "$CANDIDATE_DIR/previous"
}

run_stage() {
  printf '[callharbor] stage %s\n' "$1"
  case "$1" in
    lint) stage_lint ;;
    go-test) stage_go_test ;;
    web) stage_web ;;
    compose-e2e) stage_compose_e2e ;;
    browser-e2e) stage_browser_e2e ;;
    candidate) stage_candidate ;;
  esac
}

check_ci_matrix

if (( STAGE_GIVEN )); then
  stages=("$STAGE")
elif [[ "$MODE" == --quick ]]; then
  stages=("${QUICK_STAGES[@]}")
else
  stages=("${FULL_STAGES[@]}")
fi
for stage in "${stages[@]}"; do
  run_stage "$stage"
done

if [[ ! -f go.mod || ! -f web/package.json ]]; then
  echo '[callharbor] NOTE: application source is incomplete; checks do not prove product functionality'
fi
if (( STAGE_GIVEN )); then
  printf '[callharbor] %s verification completed (stage %s)\n' "$MODE" "$STAGE"
else
  printf '[callharbor] %s verification completed\n' "$MODE"
fi
