#!/usr/bin/env bash
# Renders the OBS package kubetail-desktop, from .github/ci-config/obs/
# kubetail-desktop/, into <out dir>: its _service, which downloads the
# release's vendored source and checks <sha256>, and kubetail-desktop.spec.
# publish-desktop-obs.yml commits both, and build-obs-package.sh builds the
# spec. The spec's BuildRequires take Go and Rust at least as new as the
# major.minor the repo pins.
#
# A prerelease <x>.<y>.<z>-<pre> becomes RPM Version <x>.<y>.<z> and Release
# 0.<pre>, which sorts before the final's Release 1, as check-release-version.sh
# maps an rc. OBS takes finals alone; CI builds the commit's 0.0.0-g<sha>.
#
# Usage: scripts/render-obs-package.sh <version> <sha256> <out dir>
#   (needs envsubst)
set -euo pipefail

usage="usage: render-obs-package.sh <version> <sha256> <out dir>"
version="${1:?$usage}"
sha256="${2:?$usage}"
out_dir="${3:?$usage}"

if [[ ! "$version" =~ ^([0-9]+\.[0-9]+\.[0-9]+)(-([0-9A-Za-z.-]+))?$ ]]; then
  echo "not a version without build metadata: $version" >&2
  exit 1
fi
rpm_version="${BASH_REMATCH[1]}"
prerelease="${BASH_REMATCH[3]}"
if [[ ! "$sha256" =~ ^[0-9a-f]{64}$ ]]; then
  echo "not a SHA-256: $sha256" >&2
  exit 1
fi

rpm_release=1
if [ -n "$prerelease" ]; then
  # An RPM Release cannot hold a `-`.
  rpm_release="0.${prerelease//-/.}"
fi

desktop="$(cd "$(dirname "$0")/.." && pwd)"
template_dir="$desktop/../../.github/ci-config/obs/kubetail-desktop"
# major.minor: a distro's Go provides golang(API) = <x>.<y>, which RPM sorts
# before <x>.<y>.<z>.
go_version="$(sed -n 's/^go \([0-9]*\.[0-9]*\).*/\1/p' "$desktop/sidecar/go.mod")"
rust_version="$(sed -n 's/^channel = "\([0-9]*\.[0-9]*\).*"/\1/p' "$desktop/src-tauri/rust-toolchain.toml")"
if [ -z "$go_version" ] || [ -z "$rust_version" ]; then
  echo "found no Go version in sidecar/go.mod or Rust channel in src-tauri/rust-toolchain.toml" >&2
  exit 1
fi

render() {
  # shellcheck disable=SC2016 # envsubst's list of variables to expand
  VERSION="$version" SHA256="$sha256" RPM_VERSION="$rpm_version" RPM_RELEASE="$rpm_release" \
    GO_VERSION="$go_version" RUST_VERSION="$rust_version" TIMESTAMP="$(LC_ALL=C date -u '+%a %b %d %Y')" \
    envsubst '${VERSION} ${SHA256} ${RPM_VERSION} ${RPM_RELEASE} ${GO_VERSION} ${RUST_VERSION} ${TIMESTAMP}' \
    <"$template_dir/$1.tmpl" >"$out_dir/$1"
}
mkdir -p "$out_dir"
render _service
render kubetail-desktop.spec
