#!/usr/bin/env bash
# Tests scripts/select-release.sh with fictional release lists in a throwaway directory. Not a test
# framework: each case runs the selector and asserts its exit status and printed output.
set -Eeuo pipefail

SCRIPT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/select-release.sh"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/callharbor-select-test.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT

fail() { echo "select-release-test: FAIL $*" >&2; exit 1; }

# release TAG [draft|prerelease|published] writes one gh-shaped JSON entry to stdout.
release() {
  local draft=false pre=false
  [[ "${2:-}" == draft ]] && draft=true
  [[ "${2:-}" == prerelease ]] && pre=true
  printf '{"tagName":"%s","isDraft":%s,"isPrerelease":%s}' "$1" "$draft" "$pre"
}
# list ENTRY... prints the entries as one JSON array, the shape gh release list returns.
list() { local IFS=,; printf '[%s]' "$*"; }

# expect_out LABEL WANT_OUTPUT [ARGS...] reads the list from $LIST and asserts the exact stdout.
expect_out() {
  local label="$1" want="$2" got
  shift 2
  got="$(printf '%s' "$LIST" | bash "$SCRIPT" "$@")" || fail "$label exited non-zero"
  [[ "$got" == "$want" ]] || fail "$label printed '$got', want '$want'"
}

# expect_reject LABEL [ARGS...] reads the list from $LIST and asserts a nonzero exit.
expect_reject() {
  local label="$1"
  shift
  if printf '%s' "$LIST" | bash "$SCRIPT" "$@" >/dev/null 2>&1; then
    fail "$label was accepted"
  fi
}

# Drafts, prereleases and non-stable tag names never win, even when they are the highest.
LIST="$(list "$(release v1.4.0 draft)" "$(release v1.3.0 prerelease)" "$(release v1.2.0)" \
  "$(release v1.1.0-rc.1)" "$(release nightly)" "$(release v1.1.0)")"
expect_out "drafts and prereleases excluded" v1.2.0

# A later stable release in the same list moves the selection with no change to the script.
LIST="$(list "$(release v1.2.0)" "$(release v1.1.0)" "$(release v1.3.0)")"
expect_out "later stable release is selected" v1.3.0

# Numeric order: v1.10.0 is higher than v1.9.0, which a string sort would get wrong.
LIST="$(list "$(release v1.9.0)" "$(release v1.10.0)" "$(release v1.2.0)")"
expect_out "numeric order" v1.10.0

# --below is strict and only considers lower stable releases.
expect_out "below excludes the tag itself" v1.9.0 --below v1.10.0
expect_out "below skips higher stable releases" v1.2.0 --below v1.3.0
LIST="$(list "$(release v1.2.0)" "$(release v1.3.0 draft)")"
expect_out "below with only a draft above" v1.2.0 --below v1.3.0

# No match prints nothing and exits 0.
LIST="$(list)"
expect_out "empty list" ""
LIST="$(list "$(release v1.0.0 draft)" "$(release v1.0.1 prerelease)")"
expect_out "only drafts and prereleases" ""
LIST="$(list "$(release v1.0.0)")"
expect_out "no release below the first" "" --below v1.0.0

# Malformed input and arguments fail non-zero.
LIST='not json'
expect_reject "malformed JSON"
LIST='{"tagName":"v1.0.0"}'
expect_reject "object instead of list"
LIST='[{"tagName":"v1.0.0","isDraft":"no","isPrerelease":false}]'
expect_reject "non-boolean draft flag"
LIST="$(list)"
expect_reject "unknown argument" --latest
expect_reject "--below without a valid tag" --below 1.0.0
expect_reject "--below without a value" --below

echo "select-release-test: passed"
