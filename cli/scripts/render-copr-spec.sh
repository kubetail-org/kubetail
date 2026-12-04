#!/usr/bin/env bash
# Prints the CLI's COPR spec, kubetail, for a vendored source archive, rendered
# from .github/ci-config/copr/kubetail-cli/kubetail.spec.tmpl.
# publish-cli-copr.yml publishes it, and build-copr-package.sh builds from it.
#
# The version is the archive's. A final is Version <x>.<y>.<z>, Release 1. A
# prerelease <x>.<y>.<z>-<p>, which only check-builds-cli.yml renders, is
# Release 0.<p>, since an rpm's Version takes no hyphen. The Go it requires is
# the go line of the archive's cli/go.mod, which Go enforces on the build, so
# re-publishing an older release requires that release's Go.
#
# Usage: cli/scripts/render-copr-spec.sh <archive>
#   <archive> is kubetail-<version>-vendored.tar.gz.   (needs envsubst)
set -euo pipefail

archive="${1:?usage: render-copr-spec.sh <archive>}"
name="$(basename "$archive")"
if [[ ! "$name" =~ ^kubetail-(([0-9]+\.[0-9]+\.[0-9]+)(-([0-9A-Za-z.]+))?)-vendored\.tar\.gz$ ]]; then
  echo "not a kubetail vendored source archive of a SemVer version without build metadata: $name" >&2
  exit 1
fi
version="${BASH_REMATCH[1]}"
rpm_version="${BASH_REMATCH[2]}"
rpm_release=1
if [ -n "${BASH_REMATCH[4]}" ]; then
  rpm_release="0.${BASH_REMATCH[4]}"
fi

# build-vendored-source.sh puts every file under kubetail-<version>/.
go_version="$(tar -xzOf "$archive" "kubetail-$version/cli/go.mod" | awk '$1 == "go" {print $2}')"
if [ -z "$go_version" ]; then
  echo "no go line in the archive's cli/go.mod" >&2
  exit 1
fi

cli_dir="$(cd "$(dirname "$0")/.." && pwd)"
# shellcheck disable=SC2016 # envsubst's list of variables to expand
VERSION="$version" RPM_VERSION="$rpm_version" RPM_RELEASE="$rpm_release" \
  GO_VERSION="$go_version" TIMESTAMP="$(LC_ALL=C date -u '+%a %b %e %Y')" \
  envsubst '${VERSION} ${RPM_VERSION} ${RPM_RELEASE} ${GO_VERSION} ${TIMESTAMP}' \
  <"$cli_dir/../.github/ci-config/copr/kubetail-cli/kubetail.spec.tmpl"
