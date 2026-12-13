#!/usr/bin/env bash
# Renders the OBS package kubetail-cli, from .github/ci-config/obs/
# kubetail-cli/, into <out dir>: its _service, which downloads the release's
# vendored source and checks its SHA-256, and kubetail-cli.spec.
# publish-cli-obs.yml commits both, and build-obs-package.sh builds the spec.
# The version, the SHA-256 and the spec's Go floor, the go line of cli/go.mod,
# come from <archive>, so a package renders for the release it builds, not for
# the checkout that runs this.
#
# A prerelease <x>.<y>.<z>-<pre> becomes RPM Version <x>.<y>.<z> and Release
# 0.<pre>, which sorts before the final's Release 1. OBS takes finals alone;
# CI builds the commit's 0.0.0-g<sha>.
#
# Usage: cli/scripts/render-obs-package.sh <archive> <out dir>
#   <archive> is kubetail-<version>-vendored.tar.gz. (needs envsubst)
set -euo pipefail

usage="usage: render-obs-package.sh <archive> <out dir>"
archive="${1:?$usage}"
out_dir="${2:?$usage}"

name="$(basename "$archive")"
if [[ ! "$name" =~ ^kubetail-(.+)-vendored\.tar\.gz$ ]]; then
  echo "not a kubetail vendored source archive: $name" >&2
  exit 1
fi
version="${BASH_REMATCH[1]}"
if [[ ! "$version" =~ ^([0-9]+\.[0-9]+\.[0-9]+)(-([0-9A-Za-z.-]+))?$ ]]; then
  echo "not a version without build metadata: $version" >&2
  exit 1
fi
rpm_version="${BASH_REMATCH[1]}"
prerelease="${BASH_REMATCH[3]}"
sha256="$(sha256sum "$archive" | cut -d ' ' -f 1)"

rpm_release=1
if [ -n "$prerelease" ]; then
  # An RPM Release cannot hold a `-`.
  rpm_release="0.${prerelease//-/.}"
fi

template_dir="$(dirname "$0")/../../.github/ci-config/obs/kubetail-cli"
# The full version: openSUSE's go<x>.<y> provides go = <x>.<y>.<z>, while its
# golang(API) = <x>.<y> would let an older patch than the go line through.
go_version="$(tar -xzOf "$archive" "kubetail-$version/cli/go.mod" | sed -n 's/^go \([0-9][0-9.]*\)$/\1/p')"
if [ -z "$go_version" ]; then
  echo "found no Go version in $name's cli/go.mod" >&2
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
