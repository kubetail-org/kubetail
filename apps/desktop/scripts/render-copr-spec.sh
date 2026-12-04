#!/usr/bin/env bash
# Prints kubetail-desktop's COPR spec for a version, rendered from
# .github/ci-config/copr/kubetail-desktop.spec.tmpl. publish-desktop-copr.yml
# publishes it, and build-copr-package.sh builds from it.
#
# The rpm's version is mapped as the release's .rpm maps it: a final is
# Version <x>.<y>.<z>, Release 1, and a prerelease <x>.<y>.<z>-<p> is Release
# 0.<p>, which sorts before the final. The Go and Rust it requires are the
# ones the repo pins, the versions the archive's VENDORED.md names.
#
# Usage: scripts/render-copr-spec.sh <version>
set -euo pipefail

version="${1:?usage: render-copr-spec.sh <version>}"
if [[ ! "$version" =~ ^([0-9]+\.[0-9]+\.[0-9]+)(-([0-9A-Za-z.]+))?$ ]]; then
  echo "not a SemVer version without build metadata: $version" >&2
  exit 1
fi
rpm_version="${BASH_REMATCH[1]}"
rpm_release=1
if [ -n "${BASH_REMATCH[3]}" ]; then
  rpm_release="0.${BASH_REMATCH[3]}"
fi

desktop_dir="$(cd "$(dirname "$0")/.." && pwd)"
go_version="$(awk '$1 == "go" {print $2}' "$desktop_dir/sidecar/go.mod")"
rust_version="$(sed -n 's/^channel = "\(.*\)"$/\1/p' "$desktop_dir/src-tauri/rust-toolchain.toml")"
if [ -z "$go_version" ] || [ -z "$rust_version" ]; then
  echo "no go line in sidecar/go.mod or channel in src-tauri/rust-toolchain.toml" >&2
  exit 1
fi

# shellcheck disable=SC2016 # envsubst's list of variables to expand
VERSION="$version" RPM_VERSION="$rpm_version" RPM_RELEASE="$rpm_release" \
  GO_VERSION="$go_version" RUST_VERSION="$rust_version" \
  TIMESTAMP="$(LC_ALL=C date -u '+%a %b %d %Y')" \
  envsubst '${VERSION} ${RPM_VERSION} ${RPM_RELEASE} ${GO_VERSION} ${RUST_VERSION} ${TIMESTAMP}' \
  <"$desktop_dir/../../.github/ci-config/copr/kubetail-desktop.spec.tmpl"
