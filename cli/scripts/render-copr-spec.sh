#!/usr/bin/env bash
# Prints the CLI's COPR spec, kubetail, for a version, rendered from
# .github/ci-config/copr/kubetail-cli/kubetail.spec.tmpl.
# publish-cli-copr.yml publishes it, and build-copr-package.sh builds from it.
#
# A final is Version <x>.<y>.<z>, Release 1. A prerelease <x>.<y>.<z>-<p>,
# which only check-builds-cli.yml renders, is Release 0.<p>, since an rpm's
# Version takes no hyphen. The Go it requires is cli/go.mod's go line, which
# Go enforces on the build.
#
# Usage: cli/scripts/render-copr-spec.sh <version>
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

cli_dir="$(cd "$(dirname "$0")/.." && pwd)"
go_version="$(awk '$1 == "go" {print $2}' "$cli_dir/go.mod")"
if [ -z "$go_version" ]; then
  echo "no go line in cli/go.mod" >&2
  exit 1
fi

# shellcheck disable=SC2016 # envsubst's list of variables to expand
VERSION="$version" RPM_VERSION="$rpm_version" RPM_RELEASE="$rpm_release" \
  GO_VERSION="$go_version" TIMESTAMP="$(LC_ALL=C date -u '+%a %b %e %Y')" \
  envsubst '${VERSION} ${RPM_VERSION} ${RPM_RELEASE} ${GO_VERSION} ${TIMESTAMP}' \
  <"$cli_dir/../.github/ci-config/copr/kubetail-cli/kubetail.spec.tmpl"
