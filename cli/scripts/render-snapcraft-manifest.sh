#!/usr/bin/env bash
# Renders the CLI's snapcraft.yaml for a release, from
# .github/ci-config/snapcraft/kubetail-cli/snapcraft.yaml.tmpl, into
# <out dir>/snapcraft.yaml. The snap's build downloads the release's Linux
# tarball for the architecture it builds on, unchecksummed: the template takes
# no SHA256SUMS. publish-cli-snapcraft.yml builds and publishes it, and
# check-builds-cli.yml builds and installs it.
#
# Usage: [RELEASE_URL=…] cli/scripts/render-snapcraft-manifest.sh <version> <out dir>
#   RELEASE_URL is where the tarballs are downloaded from: the release's by
#   default.
#   (needs envsubst)
set -euo pipefail

usage="usage: render-snapcraft-manifest.sh <version> <out dir>"
version="${1:?$usage}"
out_dir="${2:?$usage}"

# shellcheck source=cli/scripts/lib/manifest.sh
. "$(dirname "$0")/lib/manifest.sh"
check_version "$version"
templates="$(cd "$(dirname "$0")/../.." && pwd)/.github/ci-config/snapcraft/kubetail-cli"

mkdir -p "$out_dir"
# The template's own shell variables are ${…} too, so its placeholders carry
# a TMPL_ prefix.
# shellcheck disable=SC2016 # envsubst's list of variables to expand
TMPL_VERSION="$version" TMPL_RELEASE_URL="$(release_url "$version")" \
  envsubst '${TMPL_VERSION} ${TMPL_RELEASE_URL}' \
  <"$templates/snapcraft.yaml.tmpl" >"$out_dir/snapcraft.yaml"
