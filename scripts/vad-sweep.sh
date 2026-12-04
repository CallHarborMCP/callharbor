#!/usr/bin/env bash
# Reproduces the VAD constant sweeps in docs/protocol/FEASIBILITY.md §7.
#
# Each run copies the tree to a scratch directory, changes one constant there,
# runs the TestVAD scenarios and keeps the output. The working tree is never
# modified. Runs that fail a committed assertion exit non-zero and still write
# their VAD_EVIDENCE lines.
#
# Usage: scripts/vad-sweep.sh <output-dir>
set -u

REPO="$(cd "$(dirname "$0")/.." && pwd)"
OUT="${1:?usage: scripts/vad-sweep.sh <output-dir>}"
mkdir -p "$OUT"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

(cd "$REPO" && tar --exclude=.git --exclude=node_modules -cf - .) | (cd "$WORK" && tar -xf -)
VAD="$WORK/internal/audio/vad.go"
BRIDGE="$WORK/internal/voicebridge/bridge.go"
cp "$VAD" "$WORK/vad.go.orig"
cp "$BRIDGE" "$WORK/bridge.go.orig"

run() { # label file orig sed-expression
  cp "$WORK/$3" "$2"
  sed -i "$4" "$2"
  (cd "$WORK" && mise exec -- go test -count=1 -run TestVAD -v ./internal/voicebridge/) > "$OUT/$1.txt" 2>&1
  echo "$1 exit=$?"
  cp "$WORK/$3" "$2"
}

# EchoSuppression sweep (dB).
for es in 6.0 9.0 12.0 15.0 16.0 17.0 18.0 20.0 24.0 200.0; do
  run "es_$es" "$VAD" vad.go.orig "s/^\tEchoSuppression = .*/\tEchoSuppression = $es/"
done
# VADThreshold probes (absolute RMS, committed value 520).
run thr_300 "$VAD" vad.go.orig "s/^\tVADThreshold = .*/\tVADThreshold = 300.0/"
run thr_700 "$VAD" vad.go.orig "s/^\tVADThreshold = .*/\tVADThreshold = 700.0/"
# VADHangover probes (committed value 400 ms).
run hang_300 "$VAD" vad.go.orig "s/^\tVADHangover = .*/\tVADHangover = 300 * time.Millisecond/"
run hang_250 "$VAD" vad.go.orig "s/^\tVADHangover = .*/\tVADHangover = 250 * time.Millisecond/"
# NoiseMargin probe (committed value 3.0).
run nm_2.0 "$VAD" vad.go.orig "s/^\tNoiseMargin = .*/\tNoiseMargin = 2.0/"
# EchoTail probes (committed value 600 ms).
run tail_300 "$BRIDGE" bridge.go.orig "s/^const EchoTail = .*/const EchoTail = 300 * time.Millisecond/"
run tail_900 "$BRIDGE" bridge.go.orig "s/^const EchoTail = .*/const EchoTail = 900 * time.Millisecond/"
