# Release quality and publication contract

This file is the enduring technical contract for publishing a CallHarbor stable release. Scheduling, classification, version selection, approval and tagging are handled outside this repository. Nothing here describes a planned release.

## Source and versioning

- Releases use SemVer `vX.Y.Z`. The publication path accepts only stable tags; prerelease tags are not published.
- A release is an annotated tag on a commit reachable from `origin/main` that has a successful `required.yml` push run on `main` for that exact commit SHA.
- Published tags and image tags are immutable. Never move, retag or delete them.

## Pipeline

- `.github/workflows/release.yml` runs only on pushed `v*` tags. It never runs on `pull_request`.
- Stages: validate the tag and CI result, build and attest the image, smoke-test both architectures from the packaged install, create the version and `latest` image tags, publish the GitHub Release, verify the published release.
- Retries are idempotent. An existing published release is verified without republishing. A draft release is reused. Existing git tags and image tags are never moved, and duplicate releases are never created.
- Actions used by `release.yml` are pinned by full commit SHA.

## Release notes

- Notes are the factual body of the annotated tag message, extracted by `scripts/release-notes.sh`. The message is data and is never executed.
- Empty, title-only, generic-title and placeholder notes are rejected. A placeholder is a line that is only `TODO`, `TBD`, `FIXME` or `placeholder` (optionally as a list item), a line starting with one of those followed by `:` or ` -`, or any line containing `lorem ipsum`. There are no committed per-version notes files and no generic fallback.
- The GitHub Release body is the tag notes followed by a generated "Artifacts and verification" section (image digest, source commit, checksum and attestation commands).
- The tag notes must state the features that actually shipped, the known limitations and the upgrade path from the previous release. They must disclose whether Telnyx behavior was verified by simulation or by a live call.
- The generated "Artifacts and verification" section provides the checksums, the image digest and registry artifacts, and the source commit, so the tag notes need not repeat them.
- Product, documentation and evidence content follows `DOCUMENTATION.md`, `TEST_STRATEGY.md` ("Release evidence and honesty") and `UX.md`.

## Artifacts

- Image: the root `Dockerfile` built for `linux/amd64` and `linux/arm64` and published by digest as an OCI image index in `ghcr.io/callharbormcp/callharbor`.
- The version tag `vX.Y.Z` and `latest` point at the same index digest. `latest` moves only when the release is the highest published stable release.
- Release assets: `compose.yaml`, `example.env` (with `CALLHARBOR_IMAGE` pinned to the image digest), `INSTALL.txt` and `SHA256SUMS`, built by `scripts/release-package.sh`.
- GitHub artifact attestations (Sigstore build provenance) cover the image digest and each release asset. They must name the exact source commit, the tag ref and the signer workflow `CallHarborMCP/callharbor/.github/workflows/release.yml`.

## Gates before publication

Publication happens only after all of these succeed:

1. Attestations and `SHA256SUMS` verify for the image digest and the assets.
2. Clean-artifact smoke test (`scripts/release-smoke.sh`) passes on native amd64 and arm64 runners. It runs the packaged install, first-admin setup, login, populated data through the public API, online and offline backups, an upgrade from the previous published release when one exists (started from its own published package, which `scripts/verify-release-artifacts.sh` verifies first), and a restore into a fresh volume with rollback to the previous image. Each start asserts the running image reference.
3. The digest, version tag and (for the highest release) `latest` are readable without credentials.

A failed gate leaves the draft release in place. Re-running the workflow is safe.

## Post-publication verification

`bash scripts/verify-release-artifacts.sh vX.Y.Z --check-latest` runs without Docker login and checks:

- the release is published, stable and has the four assets;
- the tag is annotated and its commit is an ancestor of `origin/main`;
- the image index contains `linux/amd64` and `linux/arm64`;
- `SHA256SUMS` verifies, and each asset and the image digest have attestations with the exact source commit, signer workflow and tag ref;
- with `--check-latest`, when `vX.Y.Z` is the highest published stable release, `latest` has the same digest as `vX.Y.Z`.

## Release evidence

Before tagging, the candidate commit must have:

- green `required.yml` on that exact commit. The `verify` job runs `scripts/verify-local.sh` in full mode, which includes the production Docker and browser end-to-end gates and the `candidate` stage. The `candidate` stage selects the previous published release, then smoke-tests the candidate's digest reference (clean install) and its version-tag reference (an upgrade from that previous release). The `arm64-candidate` job runs the same stage natively on arm64. The release-notes and release-selection tests run in `verify-local.sh`;
- the product, security, performance, screenshot and documentation evidence required by `TEST_STRATEGY.md`, `UX.md` and `DOCUMENTATION.md`;
- independent review of the release notes and documentation;
- clean install, upgrade, rollback and recovery evidence per `docs/operations/backup-restore.md`.

## Disclosure of what only publication exercises

Ordinary CI cannot exercise these; they are verified only when a release is published: GHCR push, attestation storage and verification of the published package, anonymous GHCR readability, GitHub Release creation, and the multi-platform cross-compiled buildx release build itself (CI builds natively per architecture). The candidate stage and `arm64-candidate` do run a version-to-version upgrade from the previous published release, but they check it against the candidate's own build, not against the published image. When no earlier stable release exists, the upgrade step is not applicable and the smoke test runs the install and restore only.

Live Telnyx or provider calls are not a release prerequisite. Autonomous emulator qualification (#106, see `docs/protocol/FEASIBILITY.md`) remains the basis for release decisions. `Live Telnyx tested` stays false unless a permitted live call was actually made.

## Least privilege

- Publication permissions (`contents: write`, `packages: write`, `id-token: write`, `attestations: write`) are granted only to jobs in `release.yml` that run on tag pushes.
- Workflows triggered by `pull_request` run with read-only permissions and never receive publication credentials.

## Dependency audit before publication

- The `validate` job runs `mise run audit` (govulncheck and npm audit) before the first publication of a tag. It is skipped when the release state is already `published`, so a published tag is verified, not re-audited. Re-running all jobs for a tag that is not yet published repeats the audit, so an advisory published in the meantime blocks the retry.
