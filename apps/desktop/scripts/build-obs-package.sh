#!/usr/bin/env bash
# Builds the OBS package kubetail-desktop from the vendored source archive into
# <out dir>, with no network, as OBS does: it renders the spec with
# render-obs-package.sh, installs the spec's BuildRequires in an <image>
# container, then runs rpmbuild -bb in that image with --network none. A
# BuildRequires openSUSE lacks, or a dependency the archive lacks, fails here,
# not on OBS after a release. check-builds-desktop.yml runs it daily on main.
#
# Usage: scripts/build-obs-package.sh <image> <archive> <out dir>
#   <image> is an openSUSE image, such as opensuse/leap:latest; <archive> is
#   kubetail-desktop-<version>-vendored.tar.gz. (needs docker and envsubst)
set -euo pipefail

usage="usage: build-obs-package.sh <image> <archive> <out dir>"
image="${1:?$usage}"
archive="$(realpath "${2:?$usage}")"
out_dir="${3:?$usage}"

name="$(basename "$archive")"
if [[ ! "$name" =~ ^kubetail-desktop-(.+)-vendored\.tar\.gz$ ]]; then
  echo "not a kubetail-desktop vendored source archive: $name" >&2
  exit 1
fi
version="${BASH_REMATCH[1]}"

# The build runs in a directory of this machine, as this user, rather than in
# the container's own layer, which a Docker VM may keep small.
work="$(mktemp -d)"
# The name of the container that installs the BuildRequires, and of the image
# committed from it.
builder="kubetail-desktop-obs-build"
trap 'docker rm -f "$builder" >/dev/null 2>&1; docker rmi -f "$builder" >/dev/null 2>&1; rm -rf "$work"' EXIT

mkdir -p "$work/rpmbuild/SOURCES" "$work/rpmbuild/SPECS" "$work/home"
cp "$archive" "$work/rpmbuild/SOURCES/"
bash "$(dirname "$0")/render-obs-package.sh" "$version" "$archive" "$work/rpmbuild/SPECS"

# Leap carries no Rust as new as the pin, so its OBS repository builds with
# devel:languages:rust on its path, and so does this.
docker run --name "$builder" -v "$work/rpmbuild/SPECS:/specs:ro" "$image" bash -euo pipefail -c '
  . /etc/os-release
  resolution=()
  if [ "$ID" = opensuse-leap ]; then
    zypper --non-interactive addrepo \
      "https://download.opensuse.org/repositories/devel:/languages:/rust/$VERSION_ID/" devel-languages-rust
    zypper --non-interactive --gpg-auto-import-keys refresh devel-languages-rust
    # The Leap image can ship a library newer than the -devel package its
    # repositories offer (libsqlite3-0 against sqlite3-devel), which zypper
    # refuses without this. It lets zypper downgrade the library to match;
    # OBS builds in a clean root from the repositories and never meets it.
    resolution=(--force-resolution)
  fi
  zypper --non-interactive install rpm-build
  mapfile -t requires < <(rpmspec -q --buildrequires /specs/kubetail-desktop.spec)
  zypper --non-interactive install "${resolution[@]}" "${requires[@]}"'
docker commit "$builder" "$builder" >/dev/null

docker run --rm --network none --user "$(id -u):$(id -g)" \
  -v "$work:/build" -e HOME=/build/home \
  "$builder" rpmbuild --define '_topdir /build/rpmbuild' -bb /build/rpmbuild/SPECS/kubetail-desktop.spec

mkdir -p "$out_dir"
cp "$work"/rpmbuild/RPMS/*/kubetail-desktop-*.rpm "$out_dir/"
echo "✓ $(basename "$out_dir"/kubetail-desktop-*.rpm)"
