#!/usr/bin/env bash
# Prints the desktop's GURU source ebuild, dev-util/kubetail-desktop, rendered
# from .github/ci-config/guru/kubetail-desktop/kubetail-desktop.ebuild.tmpl for
# a release's vendored source archive. publish-desktop-guru.yml publishes it
# as kubetail-desktop-<version>.ebuild, and check-guru-package.sh builds from
# it. It names no version: Portage reads one from the file name.
#
# It asks for the Go of the archive's local-server/go.mod and the Rust of its
# src-tauri/rust-toolchain.toml, or newer, the versions its VENDORED.md names.
# The floors are the release's, not the checkout's: a dispatch from main that
# republishes an older release requires that release's toolchains.
#
# Usage: scripts/render-guru-ebuild.sh <archive>   (needs envsubst)
#   <archive> is kubetail-desktop-<version>-vendored.tar.gz.
set -euo pipefail

archive="${1:?usage: render-guru-ebuild.sh <archive>}"
name="$(basename "$archive")"
if [[ ! "$name" =~ ^(kubetail-desktop-.+)-vendored\.tar\.gz$ ]]; then
  echo "not a kubetail-desktop vendored source archive: $name" >&2
  exit 1
fi
root="${BASH_REMATCH[1]}"
tree="$root/apps/desktop"
go_version="$(tar -xzOf "$archive" "$root/local-server/go.mod" | awk '$1 == "go" {print $2}')"
rust_version="$(tar -xzOf "$archive" "$tree/src-tauri/rust-toolchain.toml" | sed -n 's/^channel = "\(.*\)"$/\1/p')"
if [ -z "$go_version" ] || [ -z "$rust_version" ]; then
  echo "no go line in $name's local-server/go.mod or channel in its src-tauri/rust-toolchain.toml" >&2
  exit 1
fi

repo_dir="$(cd "$(dirname "$0")/../../.." && pwd)"
# shellcheck disable=SC2016 # envsubst's list of variables to expand
GO_VERSION="$go_version" RUST_VERSION="$rust_version" envsubst '${GO_VERSION} ${RUST_VERSION}' \
  <"$repo_dir/.github/ci-config/guru/kubetail-desktop/kubetail-desktop.ebuild.tmpl"
