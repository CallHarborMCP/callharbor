#!/usr/bin/env bash
# Tests scripts/release-notes.sh in a throwaway git repository. Not a test framework:
# each case runs the script and asserts its exit status and output bytes.
set -Eeuo pipefail

SCRIPT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/release-notes.sh"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/callharbor-notes-test.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT

REPO="$WORK/repo"
git init -q "$REPO"
cd "$REPO"
git_ci() { git -c user.name=test -c user.email=test@example.invalid -c tag.gpgSign=false "$@"; }
git_ci commit -q --allow-empty -m init

# tag_with NAME MESSAGE_FILE creates an annotated tag with verbatim message bytes.
tag_with() { git_ci tag -a --cleanup=verbatim -F "$2" "$1"; }

fail() { echo "release-notes-test: FAIL $*" >&2; exit 1; }

# Metacharacters must be data: the marker file proves that nothing was executed.
MARKER="$WORK/pwned"
cat > "$WORK/multi.txt" <<EOF
Release v1.2.0: faster sync
- Adds \$(touch $MARKER) and \`touch $MARKER\` handling; stray "double" and 'single' quotes.
- Trailing ; semicolon and \$HOME literal.

Second paragraph with more facts.
EOF
tag_with v1.2.0 "$WORK/multi.txt"
bash "$SCRIPT" v1.2.0 "$WORK/notes.out"
cmp -s "$WORK/notes.out" "$WORK/multi.txt" || fail "multiline notes were not preserved byte-for-byte"
[[ ! -e "$MARKER" ]] || fail "notes content was executed"

# Each case below must be rejected with a nonzero exit and no output file.
expect_reject() {
  local tag="$1" label="$2"
  if bash "$SCRIPT" "$tag" "$WORK/rejected.out" 2>"$WORK/err.txt"; then
    fail "$label was accepted"
  fi
  [[ ! -e "$WORK/rejected.out" ]] || fail "$label wrote an output file"
}

git_ci tag v1.2.1
expect_reject v1.2.1 "lightweight tag"

# An annotated tag object whose message is empty (git tag itself refuses this).
EMPTY_OBJ="$(printf 'object %s\ntype commit\ntag v1.2.2\ntagger t <t@example.invalid> 0 +0000\n\n' "$(git rev-parse HEAD)" | git hash-object -t tag -w --stdin)"
git update-ref refs/tags/v1.2.2 "$EMPTY_OBJ"
expect_reject v1.2.2 "empty notes"

printf 'Release v1.2.3\n' > "$WORK/title.txt"
tag_with v1.2.3 "$WORK/title.txt"
expect_reject v1.2.3 "title-only notes"

printf 'Release v1.2.4\n\nTODO: write notes\n' > "$WORK/todo.txt"
tag_with v1.2.4 "$WORK/todo.txt"
expect_reject v1.2.4 "placeholder notes"

printf 'Release v1.2.5\n\nFixes sync.\n' > "$WORK/ok-title.txt"
tag_with v1.2.5 "$WORK/ok-title.txt"
bash "$SCRIPT" v1.2.5 "$WORK/ok.out" || fail "factual notes with a title were rejected"

printf 'Release v1.2.6\n\nCallHarbor v1.2.6\n' > "$WORK/generic-body.txt"
tag_with v1.2.6 "$WORK/generic-body.txt"
expect_reject v1.2.6 "generic title repeated as the body"

printf 'Release v1.2.7\n\n- TBD\n' > "$WORK/tbd-line.txt"
tag_with v1.2.7 "$WORK/tbd-line.txt"
expect_reject v1.2.7 "placeholder-only list line"

printf 'Release v1.2.9\n\nLorem ipsum dolor sit amet.\n' > "$WORK/lorem.txt"
tag_with v1.2.9 "$WORK/lorem.txt"
expect_reject v1.2.9 "lorem ipsum placeholder text"

printf 'Release v1.2.8\n\nFix input placeholder contrast.\nTODO list moved to the roadmap.\n' > "$WORK/ok-placeholder.txt"
tag_with v1.2.8 "$WORK/ok-placeholder.txt"
bash "$SCRIPT" v1.2.8 "$WORK/ok-placeholder.out" || fail "legitimate notes mentioning placeholder words were rejected"

printf 'Subject\n\nBody text.\n' > "$WORK/rc.txt"
tag_with v1.2.3-rc.1 "$WORK/rc.txt"
expect_reject v1.2.3-rc.1 "non-stable tag"

echo "release-notes-test: passed"
