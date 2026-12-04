#!/usr/bin/env bash
# Prints the APKBUILD of Alpine's testing/kubetail for a vendored source
# archive, rendered from .github/ci-config/alpine/kubetail-cli/APKBUILD.tmpl:
# its version from the archive's name, its sha512 from its bytes.
# publish-cli-alpine.yml publishes it, and build-alpine-package.sh builds from
# it.
#
# The Go it requires is at least cli/go.mod's go line, which a Go that builds
# the CLI cannot be older than.
#
# Usage: cli/scripts/render-alpine-apkbuild.sh <archive>
#   <archive> is kubetail-<version>-vendored.tar.gz, <version> one apk accepts
#   as a pkgver: a final, or build-alpine-package.sh's mapping of another.
set -euo pipefail

archive="${1:?usage: render-alpine-apkbuild.sh <archive>}"
name="$(basename "$archive")"
if [[ ! "$name" =~ ^kubetail-([^-]+)-vendored\.tar\.gz$ ]]; then
  echo "not a kubetail vendored source archive with an apk version: $name" >&2
  exit 1
fi
version="${BASH_REMATCH[1]}"

cli_dir="$(cd "$(dirname "$0")/.." && pwd)"
go_version="$(awk '$1 == "go" {print $2}' "$cli_dir/go.mod")"
if [ -z "$go_version" ]; then
  echo "no go line in $cli_dir/go.mod" >&2
  exit 1
fi
sha512="$(sha512sum "$archive" | awk '{print $1}')"

# shellcheck disable=SC2016 # envsubst's list of variables to expand
VERSION="$version" SHA512="$sha512" GO_VERSION="$go_version" \
  envsubst '${VERSION} ${SHA512} ${GO_VERSION}' \
  <"$cli_dir/../.github/ci-config/alpine/kubetail-cli/APKBUILD.tmpl"
