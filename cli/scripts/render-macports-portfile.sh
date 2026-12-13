#!/usr/bin/env bash
# Prints the CLI's MacPorts Portfile, devel/kubetail, for a version and its
# vendored source archive, rendered from .github/ci-config/macports/
# Portfile.tmpl. publish-cli-macports.yml publishes it, and
# check-macports-port.sh builds it.
#
# The checksums are the archive's. MacPorts publishes finals alone; CI renders
# the commit's 0.0.0-g<sha>.
#
# Usage: cli/scripts/render-macports-portfile.sh <version> <archive>
#   (needs envsubst, and openssl with RIPEMD-160, as macOS's LibreSSL has)
set -euo pipefail

usage="usage: render-macports-portfile.sh <version> <archive>"
version="${1:?$usage}"
archive="${2:?$usage}"
# No build metadata: a + in a MacPorts version clashes with variant syntax.
if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "not a version without build metadata: $version" >&2
  exit 1
fi
# The Portfile's distname names the archive.
if [ "$(basename "$archive")" != "kubetail-$version-vendored.tar.gz" ]; then
  echo "not the vendored source archive of $version: $archive" >&2
  exit 1
fi

repo_dir="$(cd "$(dirname "$0")/../.." && pwd)"
size="$(wc -c <"$archive" | tr -d ' ')"
rmd160="$(openssl dgst -rmd160 "$archive" | awk '{print $NF}')"
sha256="$(openssl dgst -sha256 "$archive" | awk '{print $NF}')"

# shellcheck disable=SC2016 # envsubst's list of variables to expand
VERSION="$version" SIZE="$size" RMD160="$rmd160" SHA256="$sha256" \
  envsubst '${VERSION} ${RMD160} ${SHA256} ${SIZE}' \
  <"$repo_dir/.github/ci-config/macports/Portfile.tmpl"
