#!/usr/bin/env bash
# Prints the CLI's GURU ebuild, dev-util/kubetail, rendered from
# .github/ci-config/guru/kubetail-cli/kubetail.ebuild.tmpl for a release's
# vendored source archive. publish-cli-guru.yml publishes it as
# kubetail-<version>.ebuild, and check-guru-package.sh builds from it. It
# names no version: Portage reads one from the file name.
#
# Its BDEPEND asks for the Go of the archive's cli/go.mod or newer, so a
# Gentoo whose Go is older pulls a newer one rather than failing the build.
# The floor is the release's, not the checkout's: a dispatch from main that
# republishes an older release requires that release's Go.
#
# Usage: cli/scripts/render-guru-ebuild.sh <archive>   (needs envsubst)
#   <archive> is kubetail-<version>-vendored.tar.gz.
set -euo pipefail

archive="${1:?usage: render-guru-ebuild.sh <archive>}"
name="$(basename "$archive")"
if [[ ! "$name" =~ ^(kubetail-.+)-vendored\.tar\.gz$ ]]; then
  echo "not a kubetail vendored source archive: $name" >&2
  exit 1
fi
go_version="$(tar -xzOf "$archive" "${BASH_REMATCH[1]}/cli/go.mod" | awk '$1 == "go" {print $2}')"
if [ -z "$go_version" ]; then
  echo "no go line in $name's cli/go.mod" >&2
  exit 1
fi

repo_dir="$(cd "$(dirname "$0")/../.." && pwd)"
# shellcheck disable=SC2016 # envsubst's list of variables to expand
GO_VERSION="$go_version" envsubst '${GO_VERSION}' \
  <"$repo_dir/.github/ci-config/guru/kubetail-cli/kubetail.ebuild.tmpl"
