#!/usr/bin/env bash
# Selects a published stable release tag from the JSON of `gh release list --json tagName,isDraft,isPrerelease`.
#   gh release list -R CallHarborMCP/callharbor --limit 1000 --json tagName,isDraft,isPrerelease > releases.json
#   bash scripts/select-release.sh [--below vX.Y.Z] < releases.json
# Prints the highest published stable vX.Y.Z tag in numeric SemVer order. Drafts, prereleases and
# other tag names are excluded. With --below, only tags strictly lower than vX.Y.Z are considered.
# Prints nothing and exits 0 when no release matches. Malformed input or arguments exit non-zero.
# Callers write gh output to a file first, so a failing gh fails the step.
set -Eeuo pipefail

usage() { echo "Usage: bash scripts/select-release.sh [--below vX.Y.Z] < releases.json" >&2; exit 2; }
BELOW=""
if (( $# == 2 )) && [[ "$1" == --below ]]; then
  BELOW="$2"
  [[ "$BELOW" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || usage
elif (( $# != 0 )); then
  usage
fi

python3 -c '
import json, re, sys
below = sys.argv[1]
stable = re.compile(r"v[0-9]+\.[0-9]+\.[0-9]+")
key = lambda t: tuple(int(x) for x in t[1:].split("."))
try:
    releases = json.load(sys.stdin)
except json.JSONDecodeError as e:
    sys.exit(f"select-release: malformed JSON: {e}")
if not isinstance(releases, list):
    sys.exit("select-release: input is not a JSON list")
for r in releases:
    if not (isinstance(r, dict) and isinstance(r.get("tagName"), str)
            and isinstance(r.get("isDraft"), bool) and isinstance(r.get("isPrerelease"), bool)):
        sys.exit("select-release: malformed release entry")
published = [r["tagName"] for r in releases
             if not r["isDraft"] and not r["isPrerelease"] and stable.fullmatch(r["tagName"])]
if below:
    published = [t for t in published if key(t) < key(below)]
if published:
    print(max(published, key=key))
' "$BELOW"
