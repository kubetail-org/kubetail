#!/usr/bin/env bash
# Fails when the signing policy at <sha> is not main's: when a path that says
# which keys sign desktop updates, how, or what the app accepts before an
# upload, differs between <sha> and the head of main on POLICY_REMOTE (origin
# by default). A rerun keeps its run's commit, so without this it would sign or
# upload under keys main has since revoked, or past a check main has since
# tightened.
#
#   bash scripts/check-signing-policy-current.sh <sha>
set -euo pipefail

sha=${1:?usage: check-signing-policy-current.sh <sha>}
remote=${POLICY_REMOTE:-origin}
paths=(
  release-keys.json
  apps/desktop/src-tauri/update-keys.json
  scripts/check-desktop-release-published.sh
  scripts/check-signing-policy-current.sh
  scripts/check-update-keys.sh
  scripts/download-live-update-envelope.sh
  scripts/check-update-upload.sh
  scripts/sign-update-manifest.sh
  scripts/verify-release-checksums.sh
  scripts/lib/
  .github/workflows/publish-desktop-updates.yml
  # What publication's verify job runs: the app's own verifier.
  apps/desktop/src-tauri/examples/verify_update_envelope.rs
  apps/desktop/src-tauri/src/updater/manifest.rs
  apps/desktop/src-tauri/src/updater/dsse.rs
  apps/desktop/src-tauri/Cargo.toml
  apps/desktop/src-tauri/Cargo.lock
)

git fetch --quiet --no-tags --depth=1 "$remote" main
if ! changed=$(git diff --name-only "$sha" FETCH_HEAD -- "${paths[@]}"); then
  echo "cannot compare $sha with $remote's main" >&2
  exit 1
fi
if [ -n "$changed" ]; then
  echo "the signing policy changed on main since $sha; dispatch again:" >&2
  printf '  %s\n' "$changed" >&2
  exit 1
fi
