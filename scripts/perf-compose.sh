#!/usr/bin/env bash
# Opt-in performance measurement on the Compose end-to-end stack. It is not part
# of the required gate and verify-local.sh does not run it. See
# docs/development/performance.md for the method and what it does not measure.
#
# Each repetition is a fresh stack on its own uniquely named project:
#   1. start callharbor and its simulators (the same services as e2e-compose.sh,
#      with no overrides), and read the cold startup from the container log;
#   2. sample the callharbor container's cgroup v2 counters every 250 ms;
#   3. run phase perf (TestPerf) in a sut container, bracketed by PERF_MARK lines;
#   4. stop the sampler, read the data volume size, and restart callharbor
#      three times to read warm startups;
#   5. tear the stack down, volumes included, on every exit path.
# Only one stack runs at a time. Temp files come from mktemp.
set -Eeuo pipefail
cd "$(dirname "$0")/.."

COMPOSE_FILE="compose.test.yaml"
REPS="${PERF_REPS:-3}"
PERF_RUN="${PERF_RUN:-^TestPerf$}"
PERF_TEST_TIMEOUT="${PERF_TEST_TIMEOUT:-20m}"
STARTUP_TIMEOUT="${PERF_STARTUP_TIMEOUT:-120}"
# du runs in a throwaway container to size the data volume. It is pinned by the
# digest below, which was read from `docker image inspect` on the reference host.
VOLUME_TOOL_IMAGE="curlimages/curl@sha256:3fb7e13e5d179a845c97d78204f3f1064d1907037f26a3ebf91710571151fd93"
WARM_RESTARTS=3
SAMPLE_SECONDS=0.25
OUT="${PERF_OUT:-$(mktemp -d "${TMPDIR:-/tmp}/ch-perf.XXXXXX")}"

if [[ ! -f "$COMPOSE_FILE" ]]; then
  echo "perf-compose: $COMPOSE_FILE is missing" >&2
  exit 1
fi
if ! [[ "$REPS" =~ ^[1-9][0-9]*$ ]]; then
  echo "perf-compose: PERF_REPS must be a positive integer, got '$REPS'" >&2
  exit 1
fi
for tool in docker jq; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "perf-compose: $tool is required" >&2
    exit 1
  fi
done
if [[ ! -r /sys/fs/cgroup/cgroup.controllers ]]; then
  echo "perf-compose: cgroup v2 is required (no /sys/fs/cgroup/cgroup.controllers)" >&2
  exit 1
fi

PROJECT="ch-perf-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')"
SAMPLER_PID=""
compose() { docker compose -p "$PROJECT" -f "$COMPOSE_FILE" "$@"; }

cleanup() {
  local rc=$?
  if [[ -n "$SAMPLER_PID" ]]; then
    kill "$SAMPLER_PID" 2>/dev/null || true
    wait "$SAMPLER_PID" 2>/dev/null || true
  fi
  if (( rc != 0 )); then
    echo "perf-compose: failed with exit $rc; compose logs follow" >&2
    compose logs --no-color --timestamps >&2 || true
  fi
  compose down --volumes --remove-orphans >&2 || true
  exit "$rc"
}
trap cleanup EXIT

# sample_cgroup DIR CSV writes one row per tick: UTC microseconds, cpu usage
# (usec), memory.current, anon and file memory (bytes), and total read and
# write bytes over all block devices. It reads the cgroup files with bash
# builtins; the only fork per tick is the sleep.
sample_cgroup() {
  local dir="$1" csv="$2"
  echo "ts_us,cpu_usec,mem_current,anon,file,rbytes,wbytes" > "$csv"
  while :; do
    local ts="${EPOCHREALTIME/./}" cpu=0 anon=0 file=0 mem=0 rb=0 wb=0 k v line kv
    read -r mem < "$dir/memory.current" || true
    while read -r k v; do
      if [[ "$k" == usage_usec ]]; then cpu=$v; fi
    done < "$dir/cpu.stat"
    while read -r k v; do
      if [[ "$k" == anon ]]; then anon=$v; fi
      if [[ "$k" == file ]]; then file=$v; fi
    done < "$dir/memory.stat"
    while read -r line; do
      for kv in $line; do
        case $kv in
          rbytes=*) rb=$(( rb + ${kv#rbytes=} )) ;;
          wbytes=*) wb=$(( wb + ${kv#wbytes=} )) ;;
        esac
      done
    done < "$dir/io.stat"
    echo "$ts,$cpu,$mem,$anon,$file,$rb,$wb" >> "$csv"
    sleep "$SAMPLE_SECONDS"
  done
}

# listening_ms CID BEFORE prints the milliseconds from the container's StartedAt
# to the newest "server listening" log line (tail -n1), once the count of those
# lines is above BEFORE. On a cold start there is one such line, so it is the
# first; on a warm restart the newest is the one from that restart. Docker's log timestamps are the receive time, not the process
# time, so this is an upper bound on the process's own startup.
listening_ms() {
  local cid="$1" before="$2" n line listen_ts started_ts
  local deadline=$(( SECONDS + STARTUP_TIMEOUT ))
  while :; do
    n="$(docker logs "$cid" 2>&1 | grep -c 'server listening' || true)"
    if (( n > before )); then
      break
    fi
    if (( SECONDS >= deadline )); then
      echo "perf-compose: no 'server listening' log line within ${STARTUP_TIMEOUT}s" >&2
      return 1
    fi
    sleep 0.2
  done
  line="$(docker logs --timestamps "$cid" 2>&1 | grep 'server listening' | tail -n1)"
  listen_ts="${line%% *}"
  started_ts="$(docker inspect -f '{{.State.StartedAt}}' "$cid")"
  echo $(( ( $(date -d "$listen_ts" +%s%N) - $(date -d "$started_ts" +%s%N) ) / 1000000 ))
}

# volume_bytes prints the size of the data volume, read by a throwaway
# container with no network that runs as the callharbor uid.
volume_bytes() {
  docker run --rm --network none --user 65532:65532 \
    -v "${PROJECT}_data:/d:ro" --entrypoint du "$VOLUME_TOOL_IMAGE" -sb /d | cut -f1
}

# summary_header prints the column names of the window summary.
summary_header() {
  printf 'rep\twindow\tspan_s\tcpu_s\tcpu_pct\tbytes_written\tbytes_read\tanon_median_bytes\tanon_max_bytes\tsamples\tmem_current_max_bytes\n'
}

# summarize_window CSV WINDOW BEGIN_US END_US prints one TSV row for a window
# (without the rep column). The span runs from the last sample at or before
# BEGIN_US to the last sample at or before END_US, so CPU and I/O are deltas
# over the sampled interval that bounds the window, not an exact window value.
# Anonymous memory median and max, and the largest memory.current, are taken
# from the samples inside the window.
summarize_window() {
  local csv="$1" win="$2" b="$3" e="$4" tmp rc=0
  tmp="$(mktemp "${TMPDIR:-/tmp}/ch-perf-win.XXXXXX")"
  awk -F, -v W="$win" -v B="$b" -v E="$e" '
    NR == 1 { next }
    {
      ts = $1 + 0
      if (ts <= B) { pb_ts = ts; pb_cpu = $2 + 0; pb_rb = $6 + 0; pb_wb = $7 + 0 }
      if (ts <= E) { pe_ts = ts; pe_cpu = $2 + 0; pe_rb = $6 + 0; pe_wb = $7 + 0 }
      if (ts >= B && ts <= E) {
        n++
        anon[n] = $4 + 0
        if ($3 + 0 > mmax) mmax = $3 + 0
      }
    }
    END {
      span = (pe_ts - pb_ts) / 1e6
      cpu_s = (pe_cpu - pb_cpu) / 1e6
      pct = span > 0 ? 100 * cpu_s / span : 0
      # Median of the in-window anon samples (insertion sort; n is small).
      for (i = 2; i <= n; i++) { v = anon[i]; j = i - 1; while (j >= 1 && anon[j] > v) { anon[j + 1] = anon[j]; j-- } anon[j + 1] = v }
      if (n == 0) { med = 0; amax = 0 }
      else if (n % 2) { med = anon[(n + 1) / 2]; amax = anon[n] }
      else { med = (anon[n / 2] + anon[n / 2 + 1]) / 2; amax = anon[n] }
      printf "%s\t%.3f\t%.3f\t%.1f\t%d\t%d\t%.0f\t%.0f\t%d\t%d\n", W, span, cpu_s, pct, pe_wb - pb_wb, pe_rb - pb_rb, med, amax, n, mmax
    }' "$csv" > "$tmp" || rc=$?
  if (( rc == 0 )); then
    cat "$tmp"
  fi
  rm -f "$tmp"
  return "$rc"
}

run_rep() {
  local n="$1" dir="$OUT/rep-$1" cid cg before cold warm i rc=0 win b e
  mkdir -p "$dir"
  echo "perf-compose: repetition $n of $REPS in $dir" >&2
  echo "loadavg_before_rep=$(cut -d' ' -f1-3 /proc/loadavg)" > "$dir/loadavg.txt"
  # Top CPU consumers before the rep, so host noise is recorded, not assumed.
  ps -eo pcpu,pid,comm --sort=-pcpu > "$dir/top-cpu-before.txt" || true
  head -n 11 "$dir/top-cpu-before.txt" > "$dir/top-cpu-before.tmp" && mv "$dir/top-cpu-before.tmp" "$dir/top-cpu-before.txt"

  compose up -d callharbor proxy telnyx-sim realtime-sim live-sim >&2
  cid="$(compose ps -q callharbor)"
  if [[ -z "$cid" ]]; then
    echo "perf-compose: no callharbor container" >&2
    return 1
  fi
  cg="/sys/fs/cgroup/system.slice/docker-$cid.scope"
  if [[ ! -r "$cg/cpu.stat" || ! -r "$cg/memory.stat" || ! -r "$cg/io.stat" || ! -r "$cg/memory.current" ]]; then
    echo "perf-compose: cgroup counters are not readable at $cg (need the systemd cgroup v2 layout)" >&2
    return 1
  fi

  cold="$(listening_ms "$cid" 0)"
  echo "$cold" > "$dir/startup-cold-ms.txt"
  echo "perf-compose: cold startup ${cold} ms" >&2
  # Data volume before the perf phase, so the growth over the phase can be read.
  volume_bytes > "$dir/data-volume-before-bytes.txt"

  sample_cgroup "$cg" "$dir/samples.csv" &
  SAMPLER_PID=$!
  docker inspect -f '{{.State.StartedAt}}' "$cid" > "$dir/callharbor-started-at.txt"

  compose run --rm --no-deps -e E2E_PHASE=perf sut \
    -test.v -test.timeout="$PERF_TEST_TIMEOUT" -test.run "$PERF_RUN" > "$dir/perf.txt" 2>&1 || rc=$?
  kill "$SAMPLER_PID" 2>/dev/null || true
  wait "$SAMPLER_PID" 2>/dev/null || true
  SAMPLER_PID=""

  go tool test2json < "$dir/perf.txt" > "$dir/perf.json"
  # The result is read from the test2json stream, so it is written from the same
  # run that produced the samples. Only the TestPerf line counts, not a subtest.
  jq -r 'select(.Test == "TestPerf" and (.Action == "pass" or .Action == "fail")) | .Action' "$dir/perf.json" | tail -n1 > "$dir/testperf-result.txt"
  if (( rc != 0 )) || [[ "$(cat "$dir/testperf-result.txt")" != "pass" ]]; then
    echo "perf-compose: TestPerf did not pass (sut exit $rc); see $dir/perf.txt" >&2
    return 1
  fi
  cat "$cg/memory.peak" > "$dir/callharbor-memory-peak-bytes.txt"

  # Windows: each PERF_MARK is UTC RFC3339Nano; convert to epoch microseconds.
  grep -o 'PERF_MARK .*' "$dir/perf.txt" > "$dir/marks.txt"
  : > "$dir/marks-us.txt"
  while read -r _ ts win edge; do
    echo "$(( $(date -d "$ts" +%s%N) / 1000 )) $win $edge" >> "$dir/marks-us.txt"
  done < "$dir/marks.txt"
  : > "$dir/summary.tsv"
  while read -r win b e; do
    if ! summarize_window "$dir/samples.csv" "$win" "$b" "$e" >> "$dir/summary.tsv"; then
      echo "perf-compose: summarize failed for window $win in $dir" >&2
      return 1
    fi
  done < <(awk '$3 == "begin" { b[$2] = $1 } $3 == "end" { e[$2] = $1 } END { for (w in b) print w, b[w], e[w] }' "$dir/marks-us.txt" | sort -k2,2n)
  if [[ ! -s "$dir/summary.tsv" ]]; then
    echo "perf-compose: no PERF_MARK windows found in $dir/perf.txt" >&2
    return 1
  fi

  # Empty extracts fail the repetition: a run with no stage or barge-in lines
  # would otherwise produce an evidence set that looks complete.
  grep -o 'PERF_STAGE .*' "$dir/perf.txt" > "$dir/stages.txt" || true
  grep -o 'E2E_BARGEIN_LATENCY .*' "$dir/perf.txt" > "$dir/bargein.txt" || true
  grep -E -o '(PERF|E2E)_FIRST_AUDIO .*' "$dir/perf.txt" > "$dir/first-audio.txt" || true
  grep -o 'PERF_AGENT_END .*' "$dir/perf.txt" > "$dir/agent-end.txt" || true
  grep -o 'E2E_POST_CLEAR_MEDIA_FRAMES .*' "$dir/perf.txt" > "$dir/post-clear-media-frames.txt" || true
  grep -o 'PERF_RECORDING .*' "$dir/perf.txt" > "$dir/recording.txt" || true
  for f in stages bargein post-clear-media-frames first-audio recording; do
    if [[ ! -s "$dir/$f.txt" ]]; then
      echo "perf-compose: $f.txt is empty in $dir; the perf log has no matching lines" >&2
      return 1
    fi
  done

  volume_bytes > "$dir/data-volume-bytes.txt"
  # Growth is the data volume after the phase minus before it. Calls are counted
  # as the start_to_connect stage lines (one per drive-window call) plus the
  # barge_* window marks (one per journey call). The result is an upper bound per
  # call: the volume also holds SQLite pages and recorder output for every call,
  # and the idle window writes nothing to it.
  calls=$(( $(grep -c 'stage=start_to_connect' "$dir/perf.txt" || true) + $(grep -c 'PERF_MARK .* barge_[a-z_]* begin' "$dir/marks.txt" || true) ))
  growth=$(( $(cat "$dir/data-volume-bytes.txt") - $(cat "$dir/data-volume-before-bytes.txt") ))
  echo "$growth" > "$dir/data-volume-growth-bytes.txt"
  echo "$calls" > "$dir/calls-in-phase.txt"

  # Warm startups: restart the same container with docker stop and docker start,
  # never compose up, which would re-run the one-shot init.
  : > "$dir/startup-warm-ms.txt"
  for (( i = 1; i <= WARM_RESTARTS; i++ )); do
    docker stop "$cid" >/dev/null
    before="$(docker logs "$cid" 2>&1 | grep -c 'server listening' || true)"
    docker start "$cid" >/dev/null
    warm="$(listening_ms "$cid" "$before")"
    echo "$warm" >> "$dir/startup-warm-ms.txt"
  done
  echo "perf-compose: warm startups (ms): $(paste -sd' ' "$dir/startup-warm-ms.txt")" >&2

  # perf.txt and perf.json are kept in full so the evidence can be re-derived.
  # The sampler CSV is compressed, since it is the bulk of each rep.
  gzip -n -f "$dir/samples.csv"

  compose down --volumes --remove-orphans >&2
  SAMPLER_PID=""
  return 0
}

{
  echo "date_utc=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "commit=$(git rev-parse HEAD)"
  echo "commit_short=$(git rev-parse --short HEAD)"
  echo "working_tree_changes=$(git status --porcelain | wc -l)"
  echo "git_status_porcelain_begin"
  git status --porcelain
  echo "git_status_porcelain_end"
  echo "git_diff_head_sha256=$(git diff HEAD | sha256sum | cut -d' ' -f1)"
  echo "kernel=$(uname -r)"
  echo "cpu_model=$(lscpu | sed -n 's/^Model name:[[:space:]]*//p')"
  echo "nproc=$(nproc)"
  echo "mem_total_kib=$(awk '/MemTotal/ { print $2 }' /proc/meminfo)"
  echo "docker_server=$(docker info --format '{{.ServerVersion}}')"
  echo "docker_cgroup_driver=$(docker info --format '{{.CgroupDriver}}')"
  echo "docker_cgroup_version=$(docker info --format '{{.CgroupVersion}}')"
  echo "go=$(go version)"
  echo "reps=$REPS"
  echo "perf_run=$PERF_RUN"
  echo "sample_seconds=$SAMPLE_SECONDS"
  echo "loadavg_at_start=$(cut -d' ' -f1-3 /proc/loadavg)"
} > "$OUT/env.txt"

compose build >&2
docker image inspect -f 'image=callharbor-e2e:local id={{.Id}} size_bytes={{.Size}}' callharbor-e2e:local >> "$OUT/env.txt"

for (( n = 1; n <= REPS; n++ )); do
  run_rep "$n"
done

{
  summary_header
  for (( n = 1; n <= REPS; n++ )); do
    awk -v R="$n" 'BEGIN { OFS = "\t" } { print R, $0 }' "$OUT/rep-$n/summary.tsv"
  done
} > "$OUT/summary.tsv"
echo "perf-compose: evidence in $OUT" >&2
