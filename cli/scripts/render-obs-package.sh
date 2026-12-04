#!/usr/bin/env bash
# Renders the OBS package kubetail-cli, from .github/ci-config/obs/
# kubetail-cli/, into <out dir>: its _service, which downloads the release's
# vendored source and checks <sha256>, and kubetail-cli.spec.
# publish-cli-obs.yml commits both, and build-obs-package.sh builds the spec.
# The spec's BuildRequires take a Go at least as new as cli/go.mod's go line.
#
# A prerelease <x>.<y>.<z>-<pre> becomes RPM Version <x>.<y>.<z> and Release
# 0.<pre>, which sorts before the final's Release 1. OBS takes finals alone;
# CI builds the commit's 0.0.0-g<sha>.
#
# Usage: cli/scripts/render-obs-package.sh <version> <sha256> <out dir>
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

cli="$(cd "$(dirname "$0")/.." && pwd)"
template_dir="$cli/../.github/ci-config/obs/kubetail-cli"
# The full version: openSUSE's go<x>.<y> provides go = <x>.<y>.<z>, while its
# golang(API) = <x>.<y> would let an older patch than the go line through.
go_version="$(sed -n 's/^go \([0-9][0-9.]*\)$/\1/p' "$cli/go.mod")"
if [ -z "$go_version" ]; then
  echo "found no Go version in cli/go.mod" >&2
  exit 1
fi

render() {
  # shellcheck disable=SC2016 # envsubst's list of variables to expand
  VERSION="$version" SHA256="$sha256" RPM_VERSION="$rpm_version" RPM_RELEASE="$rpm_release" \
    GO_VERSION="$go_version" TIMESTAMP="$(LC_ALL=C date -u '+%a %b %e %Y')" \
    envsubst '${VERSION} ${SHA256} ${RPM_VERSION} ${RPM_RELEASE} ${GO_VERSION} ${TIMESTAMP}' \
    <"$template_dir/$1.tmpl" >"$out_dir/$1"
}
mkdir -p "$out_dir"
render _service
render kubetail-cli.spec
