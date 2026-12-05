#!/usr/bin/env bash
# Renders Kubetail Desktop's WinGet manifests for a version, from
# .github/ci-config/winget-desktop/, into <out dir>: the version, default
# locale and installer manifests, with each MSI checksummed from the release's
# SHA256SUMS and the upgrade code tauri.conf.json pins.
# publish-desktop-winget.yml proposes them to microsoft/winget-pkgs, and
# check-builds-desktop.yml validates them.
#
# The version is a final, which WinGet publishes, or check-builds-desktop.yml's
# 0.0.0-g<sha>, which names a commit and no release: an rc never renders.
#
# Usage: apps/desktop/scripts/render-winget-manifest.sh <version> <SHA256SUMS> <out dir>
#   (needs envsubst and jq)
set -euo pipefail

usage="usage: render-winget-manifest.sh <version> <SHA256SUMS> <out dir>"
version="${1:?$usage}"
sums="${2:?$usage}"
out_dir="${3:?$usage}"
if [[ ! "$version" =~ ^([0-9]+\.[0-9]+\.[0-9]+|0\.0\.0-g[0-9a-f]{12})$ ]]; then
  echo "not a desktop final or 0.0.0-g<sha>: $version" >&2
  exit 1
fi

desktop_dir="$(cd "$(dirname "$0")/.." && pwd)"
templates="$desktop_dir/../../.github/ci-config/winget-desktop"

# sha256_of <asset>: the asset's SHA-256 from $sums, or a failure when it has none.
sha256_of() {
  local sum
  sum="$(tr -d '\r' <"$sums" | awk -v name="$1" '$2 == name || $2 == "*" name {print $1}')"
  if [[ ! "$sum" =~ ^[0-9a-f]{64}$ ]]; then
    echo "no SHA-256 of $1 in $sums" >&2
    return 1
  fi
  printf '%s\n' "$sum"
}

amd64="$(sha256_of "kubetail-desktop-$version-windows-amd64.msi")"
arm64="$(sha256_of "kubetail-desktop-$version-windows-arm64.msi")"
upgrade_code="$(tr -d '\r' <"$desktop_dir/src-tauri/tauri.conf.json" | jq -r '.bundle.windows.wix.upgradeCode // empty')"
if [[ ! "$upgrade_code" =~ ^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$ ]]; then
  echo "no upgrade code in tauri.conf.json's bundle.windows.wix" >&2
  exit 1
fi
upgrade_code="$(tr '[:lower:]' '[:upper:]' <<<"$upgrade_code")"

mkdir -p "$out_dir"
for manifest in Kubetail.KubetailDesktop Kubetail.KubetailDesktop.locale.en-US Kubetail.KubetailDesktop.installer; do
  # shellcheck disable=SC2016 # envsubst's list of variables to expand
  VERSION="$version" AMD64_SHA256="$amd64" ARM64_SHA256="$arm64" UPGRADE_CODE="$upgrade_code" \
    envsubst '${VERSION} ${AMD64_SHA256} ${ARM64_SHA256} ${UPGRADE_CODE}' \
    <"$templates/$manifest.yaml.tmpl" >"$out_dir/$manifest.yaml"
done
