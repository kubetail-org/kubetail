#!/usr/bin/env bash
# Renders an AUR package's PKGBUILD and .SRCINFO into <out dir>, from its
# .github/ci-config/aur/<package>/ templates and the checksums a release's
# SHA256SUMS lists: kubetail-bin's for the Linux binaries, kubetail-cli's for
# the vendored source archive. publish-cli-aur.yml pushes the two files, and
# build-aur-package.sh builds kubetail-cli from them.
#
# Usage: cli/scripts/render-aur-package.sh <package> <version> <SHA256SUMS> <out dir>
#   <package> is kubetail-bin or kubetail-cli; <version> is the PKGBUILD's
#   pkgver, which names the release's files.
set -euo pipefail

usage="usage: render-aur-package.sh <package> <version> <SHA256SUMS> <out dir>"
package="${1:?$usage}"
version="${2:?$usage}"
sums="${3:?$usage}"
out_dir="${4:?$usage}"

sha256() {
  tr -d '\r' <"$sums" | awk -v name="$1" '$2 == name {print $1}'
}

case "$package" in
  kubetail-bin)
    AMD64_SHA256="$(sha256 kubetail-linux-amd64)"
    ARM64_SHA256="$(sha256 kubetail-linux-arm64)"
    if [ -z "$AMD64_SHA256" ] || [ -z "$ARM64_SHA256" ]; then
      echo "$sums lacks kubetail-linux-amd64 or kubetail-linux-arm64" >&2
      exit 1
    fi
    export AMD64_SHA256 ARM64_SHA256
    ;;
  kubetail-cli)
    SHA256="$(sha256 "kubetail-$version-vendored.tar.gz")"
    if [ -z "$SHA256" ]; then
      echo "$sums lacks kubetail-$version-vendored.tar.gz" >&2
      exit 1
    fi
    export SHA256
    ;;
  *)
    echo "not a CLI AUR package: $package" >&2
    exit 1
    ;;
esac
export VERSION="$version"

template_dir="$(cd "$(dirname "$0")/../.." && pwd)/.github/ci-config/aur/$package"
# shellcheck disable=SC2016 # envsubst's list of variables to expand
vars='${VERSION} ${SHA256} ${AMD64_SHA256} ${ARM64_SHA256}'
mkdir -p "$out_dir"
envsubst "$vars" <"$template_dir/PKGBUILD.tmpl" >"$out_dir/PKGBUILD"
envsubst "$vars" <"$template_dir/SRCINFO.tmpl" >"$out_dir/.SRCINFO"
