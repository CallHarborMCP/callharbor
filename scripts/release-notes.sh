#!/usr/bin/env bash
# Extracts factual release notes from the annotated tag message of a stable release tag.
# Run inside the repository that contains the tag:
#   bash scripts/release-notes.sh vX.Y.Z OUT_FILE
# The tag message is treated as data: it is written to OUT_FILE without any shell
# evaluation. Only the PGP/SSH signature block is removed. Lightweight tags, empty,
# title-only and placeholder notes are rejected; there is no generic fallback.
set -Eeuo pipefail

if (( $# != 2 )); then
  echo "Usage: bash scripts/release-notes.sh vX.Y.Z OUT_FILE" >&2
  exit 2
fi
TAG="$1"
OUT="$2"
if [[ ! "$TAG" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "release-notes: $TAG is not a stable vX.Y.Z tag" >&2
  exit 1
fi

REF="refs/tags/$TAG"
git rev-parse -q --verify "$REF" >/dev/null || { echo "release-notes: tag $TAG not found" >&2; exit 1; }
TYPE="$(git cat-file -t "$REF")"
if [[ "$TYPE" != tag ]]; then
  echo "release-notes: $TAG must be an annotated tag (found a $TYPE object)" >&2
  exit 1
fi

RAW="$(mktemp "${TMPDIR:-/tmp}/callharbor-tag-object.XXXXXX")"
trap 'rm -f "$RAW"' EXIT
git cat-file tag "$REF" > "$RAW"

# Arguments reach Python through argv, never through the code text.
python3 - "$RAW" "$OUT" "$TAG" <<'PY'
import re
import sys

raw_path, out_path, tag = sys.argv[1:4]


def fail(message):
    sys.exit("release-notes: " + message)


with open(raw_path, "rb") as f:
    raw = f.read()
_, sep, message = raw.partition(b"\n\n")
if not sep:
    fail("tag object has no message")
try:
    text = message.decode("utf-8")
except UnicodeDecodeError:
    fail("tag message is not UTF-8")

lines = []
for line in text.split("\n"):
    if re.fullmatch(r"-----BEGIN [A-Z ]*SIGNATURE-----", line):
        break
    lines.append(line)
body = "\n".join(lines).rstrip("\n")
if not body.strip():
    fail("tag " + tag + " has empty notes")

subject, _, rest = body.partition("\n")
if not rest.strip():
    fail("tag " + tag + " has title-only notes; add a factual body after the subject")

def canon(s):
    return re.sub(r"[^a-z0-9]", "", s.lower())


generic = {canon(c) for c in (tag, tag[1:], "Release " + tag, "Release " + tag[1:],
                              "CallHarbor " + tag, "CallHarbor " + tag[1:])}
if canon(body) in generic or canon(rest) in generic:
    fail("tag " + tag + " has notes that are only the tag name or a generic title")

# A line is a placeholder if, after list markers, a placeholder word stands alone (optionally with
# punctuation) or is followed by ":" or " -", e.g. "- TBD", "TODO: write", "placeholder: notes".
# Any line containing "lorem ipsum" is also rejected. Other lines may mention these words.
PLACEHOLDER_LINE = re.compile(r"[\s\-*+>#.)\d]*(?:todo|tbd|fixme|placeholder)(?:[\W_]*$|:|\s-)", re.IGNORECASE)
if any(PLACEHOLDER_LINE.match(line.strip()) or re.search("lorem ipsum", line, re.IGNORECASE)
       for line in body.split("\n")):
    fail("tag " + tag + " has placeholder notes")

with open(out_path, "wb") as f:
    f.write((body + "\n").encode("utf-8"))
PY
