#!/usr/bin/env bash
# Runs the Compose end-to-end suite on an isolated, uniquely named project.
#
# Phases:
#   main      the main-phase tests, run in one process. TestCleanup is last.
#   prepare   TestRecoveryPrepare. It runs as a detached sut container
#             (fixed name, --no-deps). It leaves one realtime call active,
#             holds its signed media stream open, and prints a ready line.
#             After the orchestrator kills callharbor, the server drops the
#             stream. The sut records stream_dropped_at in sut-state and exits.
#   kill      The orchestrator waits (bounded) for the ready line, records the
#             kill instant in sut-state, then sends SIGKILL to callharbor while
#             the prepare sut still holds the stream. It waits (bounded) for the
#             prepare container to exit. A nonzero exit fails the run.
#   recovery  callharbor is started with docker start. TestRecoveryAfterKill
#             waits for /readyz through the proxy, asserts the handoff shows
#             stream_dropped_at, then checks the held call ended with the
#             restart reason, and the voice connections and dials are resolved.
#
# Each phase writes a JSON report (test2json). The gate requires a "pass"
# action for every entry in e2e/required-scenarios.txt in its phase. A fail,
# a skip or a missing entry exits nonzero. The stack is torn down with
# volumes on every exit path.
set -Eeuo pipefail
cd "$(dirname "$0")/.."

COMPOSE_FILE="compose.test.yaml"
REQUIRED="e2e/required-scenarios.txt"
# TestCleanup is in the main run and must run last there. It reads the run-users
# list from sut-state and counts their calls from the server, so it does not
# depend on process memory. Go runs Test functions in file-name order, and
# zz_cleanup_test.go sorts after every other main file, so it runs last.
MAIN_RUN="${E2E_MAIN_RUN:-^(TestBoundaries|TestConcurrencyIsolation|TestErrors|TestJourney|TestJourneyNoRecord|TestJourneyOutcomeRefused|TestCleanup)$}"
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
PREPARE_NAME="$PROJECT-prepare"
KILL_HELPER_NAME="$PROJECT-killat"
PREPARE_READY_TIMEOUT="${E2E_PREPARE_READY_TIMEOUT:-90}"
PREPARE_EXIT_TIMEOUT="${E2E_PREPARE_EXIT_TIMEOUT:-120}"
# -test.timeout for every sut invocation. The observed phase runtime is about
# 40 s warm (about 2x that is far below the floor), so the floor of 10 minutes
# sets it. Go's own timeout fails a hung phase with a stack dump, instead of
# leaving it to the orchestrator's bounds.
SUT_TEST_TIMEOUT="${E2E_SUT_TEST_TIMEOUT:-10m}"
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
  # The detached prepare container is removed on every exit path.
  docker rm -f "$PREPARE_NAME" >/dev/null 2>&1 || true
  # The kill-time helper has no compose labels and mounts sut-state, so it
  # must go before compose down, or the volume could not be removed.
  docker rm -f "$KILL_HELPER_NAME" >/dev/null 2>&1 || true
  compose down --volumes --remove-orphans >&2 || true
  # E2E_REPORT_COPY, when set, keeps the phase reports after the run so the
  # caller can read the test output (for example E2E_BARGEIN_LATENCY lines).
  if [[ -n "${E2E_REPORT_COPY:-}" ]]; then
    if ! { mkdir -p "$E2E_REPORT_COPY" && cp -r "$REPORT_DIR"/. "$E2E_REPORT_COPY"/; }; then
      echo "warning: could not copy e2e reports to $E2E_REPORT_COPY" >&2
    fi
  fi
  rm -rf "$REPORT_DIR"
  exit "$rc"
}
trap cleanup EXIT

# wait_for_line NAME LINE TIMEOUT polls the detached container's logs, bounded
# by TIMEOUT seconds, until one line equals LINE. It never sleeps for a time of
# day. It returns nonzero on timeout or when the container exits first.
wait_for_line() {
  local name="$1" line="$2" timeout="$3" deadline
  deadline=$(( SECONDS + timeout ))
  while (( SECONDS < deadline )); do
    # Capture first: grep -q exits on the first match, and under pipefail
    # the resulting SIGPIPE in docker logs would read as a miss.
    local logs
    logs="$(docker logs "$name" 2>&1 || true)"
    if grep -qxF -- "$line" <<<"$logs"; then
      return 0
    fi
    if [[ "$(docker inspect -f '{{.State.Running}}' "$name" 2>/dev/null)" != "true" ]]; then
      echo "e2e-compose: $name exited before printing $line" >&2
      return 1
    fi
    sleep 0.2
  done
  echo "e2e-compose: $name did not print $line within ${timeout}s" >&2
  return 1
}

# start_prepare starts the prepare sut detached under a fixed name. It runs
# the same image and the same environment as the foreground sut.
start_prepare() {
  compose run -d --no-deps --name "$PREPARE_NAME" -e "E2E_PHASE=main" sut \
    -test.v=test2json -test.timeout="$SUT_TEST_TIMEOUT" -test.run "$PREPARE_RUN" >/dev/null
}

# finish_prepare waits, bounded, for the prepare container to exit and returns
# its exit code. A container still running at the bound is a failure.
finish_prepare() {
  local rc
  if ! rc="$(timeout "$PREPARE_EXIT_TIMEOUT" docker wait "$PREPARE_NAME")"; then
    echo "e2e-compose: $PREPARE_NAME did not exit within ${PREPARE_EXIT_TIMEOUT}s" >&2
    return 1
  fi
  docker logs "$PREPARE_NAME" > "$REPORT_DIR/prepare.txt" 2>&1 || true
  go tool test2json < "$REPORT_DIR/prepare.txt" > "$REPORT_DIR/prepare.json"
  echo "e2e-compose: phase prepare report $REPORT_DIR/prepare.json (exit $rc)" >&2
  docker rm -f "$PREPARE_NAME" >/dev/null 2>&1 || true
  return "$rc"
}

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
    -test.v=test2json -test.timeout="$SUT_TEST_TIMEOUT" -test.run "$pattern" > "$raw" 2>&1 || rc=$?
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

echo "e2e-compose: start the prepare sut detached ($PREPARE_NAME)" >&2
start_prepare
if ! wait_for_line "$PREPARE_NAME" "E2E_PREPARE_READY" "$PREPARE_READY_TIMEOUT"; then
  finish_prepare || true
  exit 1
fi

echo "e2e-compose: SIGKILL callharbor while the prepare sut holds the media stream" >&2
# The kill instant goes into sut-state, in UTC RFC3339Nano, just before the
# signal. On a Linux Docker engine the containers share the host clock, so
# the prepare sut's drop time and this instant are on one clock. Recovery asserts kill_at <= drop.
# The tools image is distroless, so the file is copied in with docker cp into a
# created (never started) container that mounts sut-state. The file is 0644 so
# uid 65532 can read it; it holds no secret.
kill_at_file="$REPORT_DIR/kill-at.txt"
date -u +%Y-%m-%dT%H:%M:%S.%NZ > "$kill_at_file"
chmod 0644 "$kill_at_file"
# The image has no entrypoint, so create needs a command; it is never run.
# GNU date is required for %N; this check assumes a Linux engine and runner.
kill_helper="$(docker create --name "$KILL_HELPER_NAME" -v "${PROJECT}_sut-state:/run/sut-state" callharbor-e2e-tools:local /usr/local/bin/e2esim)" \
  || { echo "e2e-compose: could not create the kill-time helper" >&2; exit 1; }
docker cp "$kill_at_file" "$kill_helper:/run/sut-state/kill-at.txt" \
  || { docker rm -f "$kill_helper" >/dev/null 2>&1; echo "e2e-compose: could not record the kill time" >&2; exit 1; }
docker rm -f "$kill_helper" >/dev/null 2>&1 || true
compose kill -s SIGKILL callharbor
if ! finish_prepare; then
  echo "e2e-compose: prepare phase failed; the held stream was not seen to drop" >&2
  exit 1
fi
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
