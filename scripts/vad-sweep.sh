#!/usr/bin/env bash
# Reproduces the VAD constant sweeps in docs/protocol/FEASIBILITY.md §7.
#
# Each run copies the tracked files of the working tree into a scratch
# directory (under TMPDIR), changes one constant there, and runs the TestVAD
# scenarios. The repository is never modified. Untracked files are not copied.
# A run whose sed does not change its constant is an error, so a probe cannot
# silently repeat the committed value.
#
# The script exits 0 once every probe has run. A probe that fails a committed
# assertion is printed as "LABEL exit=1" and still writes its VAD_EVIDENCE
# lines to <output-dir>/LABEL.txt. Read the exit line for each probe.
#
# Usage: scripts/vad-sweep.sh <output-dir>
set -euo pipefail

REPO="$(cd "$(dirname "$0")/.." && pwd)"
OUT="${1:?usage: scripts/vad-sweep.sh <output-dir>}"
mkdir -p "$OUT"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

# The copy step must succeed: any failure here aborts the script.
(cd "$REPO" && git ls-files -z | xargs -0 -I{} cp --parents {} "$WORK")
VAD="$WORK/internal/audio/vad.go"
cp "$VAD" "$WORK/vad.go.orig"

# run LABEL SED-EXPRESSION: apply one constant change, run TestVAD, restore.
# The probe's own exit status is recorded and does not abort the script.
run() {
  cp "$WORK/vad.go.orig" "$VAD"
  sed -i "$2" "$VAD"
  if cmp -s "$WORK/vad.go.orig" "$VAD"; then
    echo "$1 error=sed-changed-nothing"
    return
  fi
  local status=0
  (cd "$WORK" && mise exec -- go test -count=1 -run TestVAD -v ./internal/voicebridge/) > "$OUT/$1.txt" 2>&1 || status=$?
  echo "$1 exit=$status"
  cp "$WORK/vad.go.orig" "$VAD"
}

# VADThreshold probes (absolute RMS, committed value 520).
run thr_300 "s/^\tVADThreshold = .*/\tVADThreshold = 300.0/"
run thr_700 "s/^\tVADThreshold = .*/\tVADThreshold = 700.0/"
# VADHangover probes (committed value 400 ms).
run hang_300 "s/^\tVADHangover = .*/\tVADHangover = 300 * time.Millisecond/"
run hang_250 "s/^\tVADHangover = .*/\tVADHangover = 250 * time.Millisecond/"
# NoiseMargin probes (committed value 3.0). nm_0 turns the floor gate off, so
# the gate is VADThreshold alone, as on main.
run nm_0 "s/^\tNoiseMargin = .*/\tNoiseMargin = 0.0/"
run nm_2.0 "s/^\tNoiseMargin = .*/\tNoiseMargin = 2.0/"
run nm_2.5 "s/^\tNoiseMargin = .*/\tNoiseMargin = 2.5/"
run nm_4.0 "s/^\tNoiseMargin = .*/\tNoiseMargin = 4.0/"
# The committed baseline is not a probe. Run it with:
#   mise exec -- go test -count=1 -run TestVAD -v ./internal/voicebridge/
