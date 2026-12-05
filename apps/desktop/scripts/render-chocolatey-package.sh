#!/usr/bin/env bash
# Renders kubetail-desktop's Chocolatey package source for a final, from
# .github/ci-config/chocolatey-desktop/, into <out dir>: kubetail-desktop.nuspec,
# tools/chocolateyInstall.ps1, which installs the release's MSI for the
# machine's architecture checksummed from its SHA256SUMS, and
# tools/chocolateyUninstall.ps1. publish-desktop-chocolatey.yml packs, installs
# and pushes it.
#
# Finals alone: the in-app updater offers only finals, and the package's
# version is the release's.
#
# Usage: [RELEASE_URL=…] scripts/render-chocolatey-package.sh <version> <SHA256SUMS> <out dir>
#   RELEASE_URL is where the MSIs are downloaded from: the release's by
#   default.
#   (needs envsubst)
set -euo pipefail

usage="usage: render-chocolatey-package.sh <version> <SHA256SUMS> <out dir>"
version="${1:?$usage}"
sums="${2:?$usage}"
out_dir="${3:?$usage}"
if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "not a desktop final: $version" >&2
  exit 1
fi

# sha256_of <asset>: the asset's SHA-256 from $sums, or a failure.
sha256_of() {
  local sum
  sum="$(tr -d '\r' <"$sums" | awk -v name="$1" '$2 == name || $2 == "*" name {print $1}')"
  if [[ ! "$sum" =~ ^[0-9a-f]{64}$ ]]; then
    echo "no SHA-256 of $1 in $sums" >&2
    return 1
  fi
  printf '%s\n' "$sum"
}

templates="$(cd "$(dirname "$0")/../../.." && pwd)/.github/ci-config/chocolatey-desktop"
release_url="${RELEASE_URL:-https://github.com/kubetail-org/kubetail/releases/download/desktop%2Fv$version}"
amd64="$(sha256_of "kubetail-desktop-$version-windows-amd64.msi")"
arm64="$(sha256_of "kubetail-desktop-$version-windows-arm64.msi")"

mkdir -p "$out_dir/tools"
# shellcheck disable=SC2016 # envsubst's list of variables to expand
VERSION="$version" envsubst '${VERSION}' \
  <"$templates/kubetail-desktop.nuspec.tmpl" >"$out_dir/kubetail-desktop.nuspec"
# shellcheck disable=SC2016 # envsubst's list of variables to expand
VERSION="$version" RELEASE_URL="$release_url" AMD64_SHA256="$amd64" ARM64_SHA256="$arm64" \
  envsubst '${VERSION} ${RELEASE_URL} ${AMD64_SHA256} ${ARM64_SHA256}' \
  <"$templates/tools/chocolateyInstall.ps1.tmpl" >"$out_dir/tools/chocolateyInstall.ps1"
cp "$templates/tools/chocolateyUninstall.ps1" "$out_dir/tools/"
