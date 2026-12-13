#!/usr/bin/env bash
# Builds the kubetail-cli AUR package from a vendored source archive into
# <out dir>. It renders the package with render-aur-package.sh and puts the
# archive where makepkg looks for the one the PKGBUILD downloads, so makepkg
# builds from this archive and downloads nothing. It fails when the rendered
# .SRCINFO is not the one makepkg prints for the rendered PKGBUILD, since
# publish-cli-aur.yml pushes both.
#
# check-builds-cli.yml runs it in an Arch container with base-devel installed,
# as an ordinary user, since makepkg refuses root. makepkg installs Go, so the
# user needs passwordless sudo.
#
# Usage: cli/scripts/build-aur-package.sh <archive> <out dir>
#   <archive> is kubetail-<version>-vendored.tar.gz.
set -euo pipefail

file="${1:?usage: build-aur-package.sh <archive> <out dir>}"
out_dir="${2:?usage: build-aur-package.sh <archive> <out dir>}"

name="$(basename "$file")"
if [[ ! "$name" =~ ^kubetail-(.+)-vendored\.tar\.gz$ ]]; then
  echo "not a kubetail vendored source archive: $name" >&2
  exit 1
fi
version="${BASH_REMATCH[1]}"
# pacman's pkgver cannot hold a `-`. The AUR takes finals alone, which hold
# none, so this maps only the versions CI builds.
pkgver="${version//-/_}"

build_dir="$(mktemp -d)"
trap 'rm -rf "$build_dir"' EXIT

# The PKGBUILD names its source, and the directory the archive unpacks to,
# by pkgver.
source_name="kubetail-$pkgver-vendored.tar.gz"
bsdtar -czf "$build_dir/$source_name" -s "|^kubetail-$version|kubetail-$pkgver|" "@$file"
(cd "$build_dir" && sha256sum "$source_name" >SHA256SUMS)

bash "$(dirname "$0")/render-aur-package.sh" kubetail-cli "$pkgver" "$build_dir/SHA256SUMS" "$build_dir"

(
  cd "$build_dir"
  if ! diff -u .SRCINFO <(makepkg --printsrcinfo); then
    echo "SRCINFO.tmpl does not match PKGBUILD.tmpl" >&2
    exit 1
  fi
  makepkg --syncdeps --noconfirm
)

# Leaves out the -debug package makepkg splits from a source build.
mkdir -p "$out_dir"
cp "$build_dir/kubetail-cli-$pkgver"-*.pkg.tar.zst "$out_dir/"
