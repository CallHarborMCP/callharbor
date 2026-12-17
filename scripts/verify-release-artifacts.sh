#!/usr/bin/env bash
# Verify published release artifacts separately from ordinary product CI.
#   bash scripts/verify-release-artifacts.sh vX.Y.Z [--check-latest]
# --check-latest also requires 'latest' to equal the tag. It applies only when vX.Y.Z is the
# highest published stable release; otherwise the check is skipped, so a retry of an older
# release never implies latest should move.
# The source commit must be reachable from origin/main. origin/main is fetched explicitly, so the
# result does not depend on which commit is checked out (the release workflow checks out the tag).
# GHCR and the release must be readable anonymously: the checks run without docker login.
set -Eeuo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

if (( $# < 1 || $# > 2 )); then
  echo "Usage: bash scripts/verify-release-artifacts.sh vX.Y.Z [--check-latest]" >&2
  exit 2
fi
TAG="$1"
CHECK_LATEST="${2:-}"
if [[ ! "$TAG" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || [[ -n "$CHECK_LATEST" && "$CHECK_LATEST" != --check-latest ]]; then
  echo "Usage: bash scripts/verify-release-artifacts.sh vX.Y.Z [--check-latest]" >&2
  exit 2
fi

REPO="${CALLHARBOR_FULL_REPO:-CallHarborMCP/callharbor}"
IMAGE="ghcr.io/${REPO,,}"
SIGNER_WORKFLOW="$REPO/.github/workflows/release.yml"
for cmd in gh docker python3 git sha256sum curl; do
  command -v "$cmd" >/dev/null || { echo "Missing $cmd" >&2; exit 1; }
done
docker buildx version >/dev/null || { echo 'Docker buildx required' >&2; exit 1; }

WORK="$(mktemp -d "${TMPDIR:-/tmp}/callharbor-verify.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT

release_json="$(gh release view "$TAG" -R "$REPO" --json tagName,isDraft,isPrerelease,assets)"
python3 -c '
import json,sys
r=json.load(sys.stdin)
assert r["tagName"] == sys.argv[1] and not r["isDraft"] and not r["isPrerelease"], "release must be published and stable"
names={x["name"] for x in r["assets"]}
assert {"compose.yaml","example.env","INSTALL.txt","SHA256SUMS"} <= names, names
' "$TAG" <<<"$release_json"

# Source: the tag must be annotated (--force overwrites a lightweight local ref that checkout may
# have created), and its commit must be an ancestor of origin/main.
git fetch --no-tags --force origin "refs/tags/$TAG:refs/tags/$TAG"
[[ "$(git cat-file -t "refs/tags/$TAG")" == tag ]] || { echo "$TAG must be an annotated tag" >&2; exit 1; }
release_sha="$(git rev-parse "refs/tags/$TAG^{commit}")"
git fetch --no-tags origin "+refs/heads/main:refs/remotes/origin/main"
git merge-base --is-ancestor "$release_sha" refs/remotes/origin/main || {
  echo "Released commit $release_sha for $TAG is not reachable from origin/main" >&2
  exit 1
}

# Image: the version tag is a multi-platform index with amd64 and arm64 manifests.
docker buildx imagetools inspect --raw "$IMAGE:$TAG" > "$WORK/index.json"
python3 -c '
import json,sys
j=json.load(open(sys.argv[1]))
p={"{}/{}".format(m.get("platform",{}).get("os"),m.get("platform",{}).get("architecture")) for m in j.get("manifests",[])}
assert {"linux/amd64","linux/arm64"} <= p, p
a=j.get("annotations",{})
want={"org.opencontainers.image.version":sys.argv[2],"org.opencontainers.image.revision":sys.argv[3],"org.opencontainers.image.source":sys.argv[4]}
bad={k:(a.get(k),v) for k,v in want.items() if a.get(k)!=v}
assert not bad, ("index annotations differ (actual, expected)", bad)
' "$WORK/index.json" "$TAG" "$release_sha" "https://github.com/$REPO"
DIGEST="$(docker buildx imagetools inspect --format '{{.Manifest.Digest}}' "$IMAGE:$TAG")"
[[ "$DIGEST" =~ ^sha256:[0-9a-f]{64}$ ]] || { echo "Cannot resolve the $TAG index digest" >&2; exit 1; }

# Anonymous pull, independent of this shell's docker login: a pull-only bearer token without
# credentials, then the $TAG index bytes, which must hash to the index digest.
anon_fail() {
  echo "$IMAGE:$TAG is not anonymously pullable. One-time owner action on the first release: set the package public (Danger Zone → Change visibility → Public) at https://github.com/orgs/${REPO%%/*}/packages/container/${REPO#*/}/settings, then use 'Re-run failed jobs' on the same release workflow run, or 'Re-run all jobs' if more than 7 days have passed (do not re-tag)." >&2
  exit 1
}
ghcr_path="${REPO,,}"
token="$(curl -fsS "https://ghcr.io/token?scope=repository:$ghcr_path:pull" | python3 -c 'import json,sys; print(json.load(sys.stdin)["token"])' 2>/dev/null)" || anon_fail
curl -fsS -H "Authorization: Bearer $token" \
  -H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json' \
  -o "$WORK/anon-index.json" "https://ghcr.io/v2/$ghcr_path/manifests/$TAG" || anon_fail
[[ "sha256:$(sha256sum < "$WORK/anon-index.json" | cut -d' ' -f1)" == "$DIGEST" ]] || anon_fail

# latest must equal the tag only when the tag is the highest published stable release.
if [[ "$CHECK_LATEST" == --check-latest ]]; then
  gh release list -R "$REPO" --limit 1000 --json tagName,isDraft,isPrerelease > "$WORK/releases.json"
  highest="$(python3 -c '
import json,re,sys
rel=[r["tagName"] for r in json.load(open(sys.argv[1])) if not r["isDraft"] and not r["isPrerelease"] and re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+", r["tagName"])]
print(max(rel, key=lambda t: tuple(int(x) for x in t[1:].split("."))))
' "$WORK/releases.json")"
  if [[ "$highest" == "$TAG" ]]; then
    [[ "$(docker buildx imagetools inspect --format '{{.Manifest.Digest}}' "$IMAGE:latest")" == "$DIGEST" ]] || {
      echo "$TAG and latest have different OCI manifest digests" >&2
      exit 1
    }
  else
    echo "[callharbor] latest check skipped: $TAG is not the highest published stable release ($highest)" >&2
  fi
fi

# Assets: download into the private temp directory, check SHA256SUMS, then verify provenance.
gh release download "$TAG" -R "$REPO" -D "$WORK" -p compose.yaml -p example.env -p INSTALL.txt -p SHA256SUMS
(cd "$WORK" && sha256sum -c SHA256SUMS)
for asset in compose.yaml example.env INSTALL.txt SHA256SUMS; do
  gh attestation verify "$WORK/$asset" -R "$REPO" \
    --signer-workflow "$SIGNER_WORKFLOW" --source-digest "$release_sha" --source-ref "refs/tags/$TAG" >/dev/null
done

# Image provenance for the index digest: exact source SHA and signer workflow.
gh attestation verify "oci://$IMAGE@$DIGEST" -R "$REPO" \
  --signer-workflow "$SIGNER_WORKFLOW" --source-digest "$release_sha" --source-ref "refs/tags/$TAG" >/dev/null

printf '[callharbor] Verified %s (%s): assets, checksums, attestations, source tag and amd64/arm64 OCI index\n' "$TAG" "$DIGEST"
