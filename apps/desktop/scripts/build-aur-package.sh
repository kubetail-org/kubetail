#!/usr/bin/env bash
# Builds an AUR package from a release file into <out dir>: kubetail-desktop-bin
# from a .deb, or kubetail-desktop from the vendored source archive. It renders
# the package's .github/ci-config/aur/ templates with the file's checksum and
# puts the file where makepkg looks for the one the PKGBUILD downloads, so
# makepkg builds from this file and downloads nothing. It fails when the
# rendered .SRCINFO is not the one makepkg prints for the rendered PKGBUILD,
# since publish-desktop-aur.yml pushes both.
#
# check-packages-desktop.yml runs it in an Arch container with base-devel
# installed, as an ordinary user, since makepkg refuses root. kubetail-desktop
# installs its dependencies, so the user needs passwordless sudo.
#
# Usage: scripts/build-aur-package.sh <file> <out dir>
#   <file> is kubetail-desktop-<version>-linux-<amd64|arm64>.deb or
#   kubetail-desktop-<version>-vendored.tar.gz.
set -euo pipefail

file="${1:?usage: build-aur-package.sh <file> <out dir>}"
out_dir="${2:?usage: build-aur-package.sh <file> <out dir>}"

name="$(basename "$file")"
if [[ "$name" =~ ^kubetail-desktop-(.+)-linux-(amd64|arm64)\.deb$ ]]; then
  package=kubetail-desktop-bin
  # It compiles nothing, and its dependencies are checked where it is installed.
  deps=--nodeps
elif [[ "$name" =~ ^kubetail-desktop-(.+)-vendored\.tar\.gz$ ]]; then
  package=kubetail-desktop
  deps=--syncdeps
else
  echo "not a kubetail-desktop .deb or vendored source archive: $name" >&2
  exit 1
fi
version="${BASH_REMATCH[1]}"
# pacman's pkgver cannot hold a `-`. The AUR takes finals alone, which hold
# none, so this maps only the versions CI builds.
pkgver="${version//-/_}"

template_dir="$(cd "$(dirname "$0")/../../.." && pwd)/.github/ci-config/aur/$package"
build_dir="$(mktemp -d)"
trap 'rm -rf "$build_dir"' EXIT

# The PKGBUILD names its source, and the directory the archive unpacks to,
# by pkgver.
source_file="$build_dir/${name/$version/$pkgver}"
if [ "$package" = kubetail-desktop ]; then
  bsdtar -czf "$source_file" -s "|^kubetail-desktop-$version|kubetail-desktop-$pkgver|" "@$file"
else
  cp "$file" "$source_file"
fi

# One checksum fills every slot: makepkg checks only the architecture it builds.
sha256="$(sha256sum "$source_file" | cut -d ' ' -f 1)"
render() {
  # shellcheck disable=SC2016 # envsubst's list of variables to expand
  VERSION="$pkgver" SHA256="$sha256" AMD64_SHA256="$sha256" ARM64_SHA256="$sha256" \
    envsubst '${VERSION} ${SHA256} ${AMD64_SHA256} ${ARM64_SHA256}' <"$template_dir/$1"
}
render PKGBUILD.tmpl >"$build_dir/PKGBUILD"
render SRCINFO.tmpl >"$build_dir/.SRCINFO"

(
  cd "$build_dir"
  if ! diff -u .SRCINFO <(makepkg --printsrcinfo); then
    echo "SRCINFO.tmpl does not match PKGBUILD.tmpl" >&2
    exit 1
  fi
  makepkg "$deps" --noconfirm
)

# Leaves out the -debug package makepkg splits from a source build.
mkdir -p "$out_dir"
cp "$build_dir/$package-$pkgver"-*.pkg.tar.zst "$out_dir/"
