#!/usr/bin/env bash
# Runs the Compose end-to-end suite on an isolated, uniquely named project.
#
# Phases:
#   main      TestJourney and TestRecoveryPrepare. The second leaves one
#             realtime call active with media open.
#   kill      SIGKILL callharbor while that call is active, then start it.
#   recovery  TestRecoveryAfterKill. It waits for /readyz through the proxy,
#             then checks the held call ended with the restart reason.
#
# Each phase writes a JSON report (test2json). The gate requires a "pass"
# action for every entry in e2e/required-scenarios.txt in its phase. A fail,
# a skip or a missing entry exits nonzero. The stack is torn down with
# volumes on every exit path.
set -Eeuo pipefail
cd "$(dirname "$0")/.."

COMPOSE_FILE="compose.test.yaml"
REQUIRED="e2e/required-scenarios.txt"
# TestCleanup is in the main run and must run last there, so it reads the run
# users registered in that process. Go runs Test functions in file-name order,
# and zz_cleanup_test.go sorts after every other main file.
MAIN_RUN="${E2E_MAIN_RUN:-^(TestBoundaries|TestConcurrencyIsolation|TestErrors|TestJourney|TestCleanup)$}"
PREPARE_RUN="${E2E_PREPARE_RUN:-^TestRecoveryPrepare$}"
RECOVERY_RUN="${E2E_RECOVERY_RUN:-^TestRecoveryAfterKill$}"

if [[ ! -f "$COMPOSE_FILE" ]]; then
  echo "e2e-compose: $COMPOSE_FILE is missing" >&2
  exit 1
fi
if [[ ! -f "$REQUIRED" ]]; then
  echo "e2e-compose: $REQUIRED is missing" >&2
  exit 1
fi
if ! command -v jq >/dev/null 2>&1; then
  echo "e2e-compose: jq is required for the scenario gate" >&2
  exit 1
fi

PROJECT="ch-e2e-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')"
REPORT_DIR="$(mktemp -d "${TMPDIR:-/tmp}/ch-e2e-report.XXXXXX")"
compose() { docker compose -p "$PROJECT" -f "$COMPOSE_FILE" "$@"; }

GATE_DONE=0
cleanup() {
  local rc=$?
  if (( rc != 0 )); then
    echo "e2e-compose: failed with exit $rc" >&2
    # The gate summary is printed before the report directory is removed.
    if (( GATE_DONE == 0 )) && declare -F check_gate >/dev/null && [[ -d "$REPORT_DIR" ]]; then
      echo "e2e-compose: gate summary (partial, run did not reach the gate)" >&2
      check_gate || true
    fi
    echo "e2e-compose: compose logs follow" >&2
    compose logs --no-color --timestamps >&2 || true
  fi
  compose down --volumes --remove-orphans >&2 || true
  rm -rf "$REPORT_DIR"
  exit "$rc"
}
trap cleanup EXIT

# run_phase NAME PHASE PATTERN writes the phase's JSON report to
# $REPORT_DIR/NAME.json and returns the sut's exit code.
run_phase() {
  local name="$1" phase="$2" pattern="$3"
  local report="$REPORT_DIR/$name.json" raw="$REPORT_DIR/$name.txt" rc=0
  echo "e2e-compose: phase $name ($phase): $pattern" >&2
  # --no-deps keeps init from re-running against the populated secrets volume.
  # The sut writes test2json text; go tool test2json turns it into the JSON
  # report the gate reads. The sut's exit code is the phase's exit code.
  compose run --rm --no-deps -e "E2E_PHASE=$phase" sut \
    -test.v=test2json -test.run "$pattern" > "$raw" 2>&1 || rc=$?
  go tool test2json < "$raw" > "$report"
  echo "e2e-compose: phase $name report $report (exit $rc)" >&2
  return "$rc"
}

# check_gate verifies every required line has a pass action in its phase report.
check_gate() {
  local failed=0 phase test action report
  while read -r phase test; do
    report="$REPORT_DIR/$phase.json"
    if [[ ! -f "$report" ]]; then
      echo "gate: MISSING $phase $test (no report for phase $phase)" >&2
      failed=1
      continue
    fi
    action="$(jq -r --arg t "$test" \
      'select(.Test == $t and (.Action == "pass" or .Action == "fail" or .Action == "skip")) | .Action' \
      "$report" | tail -n1)"
    case "$action" in
      pass) echo "gate: PASS $phase $test" >&2 ;;
      fail) echo "gate: FAIL $phase $test" >&2; failed=1 ;;
      skip) echo "gate: SKIP $phase $test (a skip counts as a failure)" >&2; failed=1 ;;
      *)    echo "gate: MISSING $phase $test (no pass action in $report)" >&2; failed=1 ;;
    esac
  done < <(grep -Ev '^[[:space:]]*(#|$)' "$REQUIRED")
  return "$failed"
}

echo "e2e-compose: project $PROJECT, reports in $REPORT_DIR" >&2
compose build
compose up -d callharbor proxy telnyx-sim realtime-sim live-sim

run_phase main main "$MAIN_RUN"
run_phase prepare main "$PREPARE_RUN"

echo "e2e-compose: SIGKILL and start callharbor with the held call active" >&2
compose kill -s SIGKILL callharbor
# docker start, not compose start: compose start resolves depends_on and would
# re-run the one-shot init against the populated secrets volume, which init
# correctly refuses. The container is restarted as it is.
cid="$(compose ps -aq callharbor)"
if [[ -z "$cid" ]]; then
  echo "e2e-compose: no callharbor container to restart" >&2
  exit 1
fi
docker start "$cid" >/dev/null

run_phase recovery recovery "$RECOVERY_RUN"

echo "e2e-compose: gate" >&2
GATE_DONE=1
check_gate
echo "e2e-compose: all required scenarios passed" >&2
