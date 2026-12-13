#!/usr/bin/env bash
# Builds the kubetail-bin AUR package from a directory of release binaries,
# kubetail-linux-amd64, kubetail-linux-arm64 and their SHA256SUMS, into
# <out dir>. It renders the package with render-aur-package.sh and puts the
# binaries where makepkg looks for the ones the PKGBUILD downloads, so makepkg
# packages these and downloads nothing. It fails when the rendered .SRCINFO is
# not the one makepkg prints for the rendered PKGBUILD, since
# publish-cli-aur.yml pushes both.
#
# check-builds-cli.yml runs it in an Arch container with base-devel installed,
# as an ordinary user, since makepkg refuses root.
#
# Usage: cli/scripts/build-aur-bin-package.sh <version> <binaries dir> <out dir>
set -euo pipefail

usage="usage: build-aur-bin-package.sh <version> <binaries dir> <out dir>"
version="${1:?$usage}"
binaries="${2:?$usage}"
out_dir="${3:?$usage}"

# pacman's pkgver cannot hold a `-`. The AUR takes finals alone, which hold
# none, so this maps only the versions CI builds.
pkgver="${version//-/_}"

build_dir="$(mktemp -d)"
trap 'rm -rf "$build_dir"' EXIT

cp "$binaries/kubetail-linux-amd64" "$binaries/kubetail-linux-arm64" "$build_dir/"
bash "$(dirname "$0")/render-aur-package.sh" kubetail-bin "$pkgver" "$binaries/SHA256SUMS" "$build_dir"

(
  cd "$build_dir"
  if ! diff -u .SRCINFO <(makepkg --printsrcinfo); then
    echo "SRCINFO.tmpl does not match PKGBUILD.tmpl" >&2
    exit 1
  fi
  makepkg --noconfirm
)

mkdir -p "$out_dir"
cp "$build_dir/kubetail-bin-$pkgver"-*.pkg.tar.zst "$out_dir/"
