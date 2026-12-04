#!/usr/bin/env bash
# Renders the CLI's krew plugin manifest for a release, from
# .github/ci-config/krew/kubetail-cli/krew.yaml.tmpl, into <out dir>/krew.yaml,
# with each platform's tarball checksummed from the release's SHA256SUMS.
# publish-cli-krew.yml sends it to krew-index, and check-builds-cli.yml
# installs from it.
#
# Usage: [RELEASE_URL=…] cli/scripts/render-krew-manifest.sh <version> <SHA256SUMS> <out dir>
#   RELEASE_URL is where the tarballs are downloaded from: the release's by
#   default.
#   (needs envsubst)
set -euo pipefail

usage="usage: render-krew-manifest.sh <version> <SHA256SUMS> <out dir>"
version="${1:?$usage}"
sums="${2:?$usage}"
out_dir="${3:?$usage}"

# shellcheck source=cli/scripts/lib/manifest.sh
. "$(dirname "$0")/lib/manifest.sh"
check_version "$version"
templates="$(cd "$(dirname "$0")/../.." && pwd)/.github/ci-config/krew/kubetail-cli"

release_url="$(release_url "$version")"
darwin_amd64="$(sha256_of "$sums" kubetail-darwin-amd64.tar.gz)"
darwin_arm64="$(sha256_of "$sums" kubetail-darwin-arm64.tar.gz)"
linux_amd64="$(sha256_of "$sums" kubetail-linux-amd64.tar.gz)"
linux_arm64="$(sha256_of "$sums" kubetail-linux-arm64.tar.gz)"
windows_amd64="$(sha256_of "$sums" kubetail-windows-amd64.tar.gz)"
windows_arm64="$(sha256_of "$sums" kubetail-windows-arm64.tar.gz)"

mkdir -p "$out_dir"
# shellcheck disable=SC2016 # envsubst's list of variables to expand
VERSION="$version" RELEASE_URL="$release_url" \
  DARWIN_AMD64_SHA256="$darwin_amd64" DARWIN_ARM64_SHA256="$darwin_arm64" \
  LINUX_AMD64_SHA256="$linux_amd64" LINUX_ARM64_SHA256="$linux_arm64" \
  WINDOWS_AMD64_SHA256="$windows_amd64" WINDOWS_ARM64_SHA256="$windows_arm64" \
  envsubst '${VERSION} ${RELEASE_URL} ${DARWIN_AMD64_SHA256} ${DARWIN_ARM64_SHA256} ${LINUX_AMD64_SHA256} ${LINUX_ARM64_SHA256} ${WINDOWS_AMD64_SHA256} ${WINDOWS_ARM64_SHA256}' \
  <"$templates/krew.yaml.tmpl" >"$out_dir/krew.yaml"
