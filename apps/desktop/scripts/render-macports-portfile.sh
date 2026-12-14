#!/usr/bin/env bash
# Prints kubetail-desktop's MacPorts Portfile for a version and its vendored
# source archive, rendered from
# .github/ci-config/macports-desktop/Portfile.tmpl. publish-desktop-macports.yml
# publishes it, and check-macports-port.sh builds it.
#
# The checksums are the archive's, and so are the Go and Rust it requires: the
# versions the archive pins and its VENDORED.md names. The version is a final,
# which MacPorts publishes, or check-builds-desktop.yml's 0.0.0-g<sha>, which
# names a commit and no release: an rc never renders.
#
# Usage: scripts/render-macports-portfile.sh <version> <archive>
#   (needs openssl with RIPEMD-160, as macOS's LibreSSL has)
set -euo pipefail

version="${1:?usage: render-macports-portfile.sh <version> <archive>}"
archive="${2:?usage: render-macports-portfile.sh <version> <archive>}"
if [[ ! "$version" =~ ^([0-9]+\.[0-9]+\.[0-9]+|0\.0\.0-g[0-9a-f]{12})$ ]]; then
  echo "not a desktop final or 0.0.0-g<sha>: $version" >&2
  exit 1
fi
if [ "$(basename "$archive")" != "kubetail-desktop-$version-vendored.tar.gz" ]; then
  echo "not the vendored source archive of $version: $archive" >&2
  exit 1
fi

desktop_dir="$(cd "$(dirname "$0")/.." && pwd)"
root="kubetail-desktop-$version"
tree="$root/apps/desktop"
go_version="$(tar -xzOf "$archive" "$root/local-server/go.mod" | awk '$1 == "go" {print $2}')"
rust_version="$(tar -xzOf "$archive" "$tree/src-tauri/rust-toolchain.toml" | sed -n 's/^channel = "\(.*\)"$/\1/p')"
if [ -z "$go_version" ] || [ -z "$rust_version" ]; then
  echo "no go line in the archive's local-server/go.mod or channel in its src-tauri/rust-toolchain.toml" >&2
  exit 1
fi

size="$(wc -c <"$archive" | tr -d ' ')"
rmd160="$(openssl dgst -rmd160 "$archive" | awk '{print $NF}')"
sha256="$(openssl dgst -sha256 "$archive" | awk '{print $NF}')"

# shellcheck disable=SC2016 # envsubst's list of variables to expand
VERSION="$version" GO_VERSION="$go_version" RUST_VERSION="$rust_version" \
  SIZE="$size" RMD160="$rmd160" SHA256="$sha256" \
  envsubst '${VERSION} ${GO_VERSION} ${RUST_VERSION} ${SIZE} ${RMD160} ${SHA256}' \
  <"$desktop_dir/../../.github/ci-config/macports-desktop/Portfile.tmpl"
