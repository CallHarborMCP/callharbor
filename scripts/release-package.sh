#!/usr/bin/env bash
# Builds the installable asset directory for one image reference:
#   bash scripts/release-package.sh IMAGE_REF OUT_DIR
# Output: compose.yaml and example.env (CALLHARBOR_IMAGE set to IMAGE_REF), INSTALL.txt
# and SHA256SUMS over those three files. Release callers pass a digest reference;
# local candidates pass a local tag and get no published-attestation instructions.
set -Eeuo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

if (( $# != 2 )); then
  echo "Usage: bash scripts/release-package.sh IMAGE_REF OUT_DIR" >&2
  exit 2
fi
REF="$1"
OUT="$2"
# The reference is written into a sed expression and a shell heredoc, so accept only plain characters.
if [[ ! "$REF" =~ ^[A-Za-z0-9._:/@-]+$ ]]; then
  echo "release-package: unsafe image reference" >&2
  exit 1
fi

rm -rf "$OUT"
mkdir -p "$OUT"
cp compose.yaml "$OUT/compose.yaml"
sed "s|^CALLHARBOR_IMAGE=.*|CALLHARBOR_IMAGE=$REF|" example.env > "$OUT/example.env"
grep -qxF "CALLHARBOR_IMAGE=$REF" "$OUT/example.env" \
  || { echo "release-package: example.env has no CALLHARBOR_IMAGE line" >&2; exit 1; }

{
  echo "CallHarbor installation (image: $REF)"
  echo
  echo "1. Verify this directory (SHA256SUMS covers compose.yaml, example.env and this file):"
  if [[ "$REF" == *@sha256:* ]]; then
    echo "     gh attestation verify SHA256SUMS --repo CallHarborMCP/callharbor --signer-workflow CallHarborMCP/callharbor/.github/workflows/release.yml"
  fi
  echo "     sha256sum -c SHA256SUMS"
  if [[ "$REF" == *@sha256:* ]]; then
    echo "2. Verify the image attestation (GitHub build provenance for this digest):"
    echo "     gh attestation verify oci://$REF --repo CallHarborMCP/callharbor --signer-workflow CallHarborMCP/callharbor/.github/workflows/release.yml"
    echo "3. Copy example.env to .env, set CALLHARBOR_MASTER_KEY_PATH, CALLHARBOR_BACKUP_PATH"
    echo "   and CALLHARBOR_OPTIONAL_ENV_FILE, then run: docker compose config --quiet && docker compose up -d"
    echo "   Compose pulls the pinned image when it is not present locally; no separate docker pull is needed."
  else
    echo "2. This is a local candidate image, not a published release: it has no attestation."
    echo "3. Build the image with the tag above first (Compose never builds it; a missing local tag fails), then copy example.env to .env,"
    echo "   set CALLHARBOR_MASTER_KEY_PATH, CALLHARBOR_BACKUP_PATH and CALLHARBOR_OPTIONAL_ENV_FILE,"
    echo "   and run: docker compose config --quiet && docker compose up -d"
  fi
  echo
  echo "Operations: docs/operations/docker.md and docs/operations/backup-restore.md."
} > "$OUT/INSTALL.txt"

(cd "$OUT" && sha256sum compose.yaml example.env INSTALL.txt > SHA256SUMS)
printf '[callharbor] packaged %s into %s\n' "$REF" "$OUT"
