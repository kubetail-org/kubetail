#!/usr/bin/env bash
# Prints kubetail-desktop's COPR spec for a version and its vendored source
# archive, rendered from .github/ci-config/copr/kubetail-desktop.spec.tmpl.
# publish-desktop-copr.yml publishes it, and build-copr-package.sh builds from
# it.
#
# The rpm's version is mapped as the release's .rpm maps it: a final is
# Version <x>.<y>.<z>, Release 1, and a prerelease <x>.<y>.<z>-<p> is Release
# 0.<p>, which sorts before the final. The Go and Rust it requires are the
# ones the archive pins, the versions its VENDORED.md names.
#
# Usage: scripts/render-copr-spec.sh <version> <archive>
set -euo pipefail

usage="usage: render-copr-spec.sh <version> <archive>"
version="${1:?$usage}"
archive="${2:?$usage}"
if [[ ! "$version" =~ ^([0-9]+\.[0-9]+\.[0-9]+)(-([0-9A-Za-z.]+))?$ ]]; then
  echo "not a SemVer version without build metadata: $version" >&2
  exit 1
fi
rpm_version="${BASH_REMATCH[1]}"
rpm_release=1
if [ -n "${BASH_REMATCH[3]}" ]; then
  rpm_release="0.${BASH_REMATCH[3]}"
fi
if [ "$(basename "$archive")" != "kubetail-desktop-$version-vendored.tar.gz" ]; then
  echo "not the vendored source archive of $version: $archive" >&2
  exit 1
fi

desktop_dir="$(cd "$(dirname "$0")/.." && pwd)"
root="kubetail-desktop-$version"
tree="$root/apps/desktop"
go_version="$(tar -xzOf "$archive" "$root/local-server/go.mod" | awk '$1 == "go" {print $2}')"
rust_version="$(tar -xzOf "$archive" "$tree/src-tauri/rust-toolchain.toml" | sed -n 's/^channel = "\(.*\)"$/\1/p')"
if [ -z "$go_version" ] || [ -z "$rust_version" ]; then
  echo "no go line in the archive's local-server/go.mod or channel in its src-tauri/rust-toolchain.toml" >&2
  exit 1
fi

# shellcheck disable=SC2016 # envsubst's list of variables to expand
VERSION="$version" RPM_VERSION="$rpm_version" RPM_RELEASE="$rpm_release" \
  GO_VERSION="$go_version" RUST_VERSION="$rust_version" \
  TIMESTAMP="$(LC_ALL=C date -u '+%a %b %d %Y')" \
  envsubst '${VERSION} ${RPM_VERSION} ${RPM_RELEASE} ${GO_VERSION} ${RUST_VERSION} ${TIMESTAMP}' \
  <"$desktop_dir/../../.github/ci-config/copr/kubetail-desktop.spec.tmpl"
