#!/usr/bin/env bash
# Fails when the signing policy at <sha> is not main's: when a path that says
# which keys sign desktop updates, and how, differs between <sha> and the head
# of main on POLICY_REMOTE (origin by default). A rerun keeps its run's commit,
# so without this it would sign or upload under keys main has since revoked.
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
  scripts/download-live-updater-envelopes.sh
  scripts/plan-updater-upload.sh
  scripts/sign-updater-manifest.sh
  scripts/verify-release-checksums.sh
  scripts/lib/
  .github/workflows/publish-desktop-updates.yml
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
