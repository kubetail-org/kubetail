#!/usr/bin/env bash
# Checks a desktop release's files: every one is named
# kubetail-desktop-<version>-<os>-<arch>.<ext>, but the updater's manifests,
# named as installed apps read them from updates.kubetail.com, and the two
# checksum lists with their signatures. A missing, extra or misnamed file
# fails, dry run included.
#
#   bash scripts/check-desktop-release-files.sh <version> <dir> [<manifest>...]
set -euo pipefail

if [ $# -lt 2 ]; then
  echo "usage: check-desktop-release-files.sh <version> <dir> [<manifest>...]" >&2
  exit 2
fi
version=$1 dir=$2
shift 2

expected=(
  "kubetail-desktop-$version-linux-amd64.deb"
  "kubetail-desktop-$version-linux-arm64.deb"
  "kubetail-desktop-$version-linux-amd64.rpm"
  "kubetail-desktop-$version-linux-arm64.rpm"
  "kubetail-desktop-$version-darwin-universal.dmg"
  "kubetail-desktop-$version-darwin-universal.app.tar.gz"
  "kubetail-desktop-$version-windows-amd64.msi"
  "kubetail-desktop-$version-windows-arm64.msi"
  "kubetail-desktop-$version.cdx.json"
  "kubetail-desktop-$version-vendored.tar.gz"
  "$@"
  SHA256SUMS SHA256SUMS.sig SHA256SUMS.p384.sig SHA256SUMS.asc
  SHA512SUMS SHA512SUMS.sig SHA512SUMS.p384.sig SHA512SUMS.asc
)
if ! diff <(printf '%s\n' "${expected[@]}" | LC_ALL=C sort) <(find "$dir" -mindepth 1 -maxdepth 1 -exec basename {} \; | LC_ALL=C sort); then
  echo "$dir does not hold exactly the release's files: < missing, > extra" >&2
  exit 1
fi
