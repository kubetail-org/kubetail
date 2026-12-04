#!/usr/bin/env bash
# Renders the CLI's Chocolatey package source for a release, from
# .github/ci-config/chocolatey/, into <out dir>: kubetail.nuspec,
# tools/chocolateyInstall.ps1, which downloads the release's bare Windows
# binary checksummed from its SHA256SUMS, and README.md.
# publish-cli-chocolatey.yml packs and pushes it, and check-builds-cli.yml
# packs it and installs from it.
#
# Usage: [RELEASE_URL=…] cli/scripts/render-chocolatey-manifest.sh <version> <SHA256SUMS> <out dir>
#   RELEASE_URL is where the binaries are downloaded from: the release's by
#   default.
#   (needs envsubst)
set -euo pipefail

usage="usage: render-chocolatey-manifest.sh <version> <SHA256SUMS> <out dir>"
version="${1:?$usage}"
sums="${2:?$usage}"
out_dir="${3:?$usage}"

# shellcheck source=cli/scripts/lib/manifest.sh
. "$(dirname "$0")/lib/manifest.sh"
check_version "$version"
templates="$(cd "$(dirname "$0")/../.." && pwd)/.github/ci-config/chocolatey"

release_url="$(release_url "$version")"
amd64="$(sha256_of "$sums" kubetail-windows-amd64)"
arm64="$(sha256_of "$sums" kubetail-windows-arm64)"

mkdir -p "$out_dir/tools"
# shellcheck disable=SC2016 # envsubst's list of variables to expand
VERSION="$version" envsubst '${VERSION}' \
  <"$templates/kubetail.nuspec.tmpl" >"$out_dir/kubetail.nuspec"
# shellcheck disable=SC2016 # envsubst's list of variables to expand
VERSION="$version" RELEASE_URL="$release_url" AMD64_SHA256="$amd64" ARM64_SHA256="$arm64" \
  envsubst '${VERSION} ${RELEASE_URL} ${AMD64_SHA256} ${ARM64_SHA256}' \
  <"$templates/tools/chocolateyInstall.ps1.tmpl" >"$out_dir/tools/chocolateyInstall.ps1"
cp "$templates/README.md" "$out_dir/"
