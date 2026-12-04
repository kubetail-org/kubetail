#!/usr/bin/env bash
# Prints the CLI's GURU ebuild, dev-util/kubetail, rendered from
# .github/ci-config/guru/kubetail-cli/kubetail.ebuild.tmpl.
# publish-cli-guru.yml publishes it as kubetail-<version>.ebuild, and
# check-guru-package.sh builds from it. It names no version: Portage reads
# one from the file name.
#
# Its BDEPEND asks for the Go of cli/go.mod's go line or newer, so a Gentoo
# whose Go is older pulls a newer one rather than failing the build.
#
# Usage: cli/scripts/render-guru-ebuild.sh   (needs envsubst)
set -euo pipefail

cli_dir="$(cd "$(dirname "$0")/.." && pwd)"
go_version="$(awk '$1 == "go" {print $2}' "$cli_dir/go.mod")"
if [ -z "$go_version" ]; then
  echo "no go line in $cli_dir/go.mod" >&2
  exit 1
fi

# shellcheck disable=SC2016 # envsubst's list of variables to expand
GO_VERSION="$go_version" envsubst '${GO_VERSION}' \
  <"$cli_dir/../.github/ci-config/guru/kubetail-cli/kubetail.ebuild.tmpl"
