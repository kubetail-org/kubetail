#!/usr/bin/env bash
# Renders the CLI's WinGet manifests for a release, from
# .github/ci-config/winget/, into <out dir>: the version, default locale and
# installer manifests, with each Windows zip checksummed from the release's
# SHA256SUMS. publish-cli-winget.yml proposes them to microsoft/winget-pkgs,
# and check-builds-cli.yml validates them and installs from them.
#
# Usage: [RELEASE_URL=…] cli/scripts/render-winget-manifest.sh <version> <SHA256SUMS> <out dir>
#   RELEASE_URL is where the zips are downloaded from: the release's by
#   default. WinGet takes only an http or https URL.
#   (needs envsubst)
set -euo pipefail

usage="usage: render-winget-manifest.sh <version> <SHA256SUMS> <out dir>"
version="${1:?$usage}"
sums="${2:?$usage}"
out_dir="${3:?$usage}"

# shellcheck source=cli/scripts/lib/manifest.sh
. "$(dirname "$0")/lib/manifest.sh"
check_version "$version"
templates="$(cd "$(dirname "$0")/../.." && pwd)/.github/ci-config/winget"

release_url="$(release_url "$version")"
amd64="$(sha256_of "$sums" kubetail-windows-amd64.zip)"
arm64="$(sha256_of "$sums" kubetail-windows-arm64.zip)"

mkdir -p "$out_dir"
for manifest in Kubetail.Kubetail Kubetail.Kubetail.locale.en-US Kubetail.Kubetail.installer; do
  # shellcheck disable=SC2016 # envsubst's list of variables to expand
  VERSION="$version" RELEASE_URL="$release_url" AMD64_SHA256="$amd64" ARM64_SHA256="$arm64" \
    envsubst '${VERSION} ${RELEASE_URL} ${AMD64_SHA256} ${ARM64_SHA256}' \
    <"$templates/$manifest.yaml.tmpl" >"$out_dir/$manifest.yaml"
done
