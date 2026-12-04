#!/usr/bin/env bash
# Prints the APKBUILD of Alpine's testing/kubetail for a vendored source
# archive, rendered from .github/ci-config/alpine/kubetail-cli/APKBUILD.tmpl:
# its version from the archive's name, its sha512 from its bytes, and the Go
# it requires from the go line of the archive's cli/go.mod, so a release
# re-published from a newer checkout still asks for its own Go.
# publish-cli-alpine.yml publishes it, and build-alpine-package.sh builds from
# it.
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

# The archive holds kubetail-<version>/, as its name says.
go_version="$(tar -xzOf "$archive" "kubetail-$version/cli/go.mod" | awk '$1 == "go" {print $2}')"
if [ -z "$go_version" ]; then
  echo "no go line in kubetail-$version/cli/go.mod of $name" >&2
  exit 1
fi
sha512="$(sha512sum "$archive" | awk '{print $1}')"

# shellcheck disable=SC2016 # envsubst's list of variables to expand
VERSION="$version" SHA512="$sha512" GO_VERSION="$go_version" \
  envsubst '${VERSION} ${SHA512} ${GO_VERSION}' \
  <"$(dirname "$0")/../../.github/ci-config/alpine/kubetail-cli/APKBUILD.tmpl"
