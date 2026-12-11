#!/usr/bin/env bash
# Builds the COPR package, kubetail-desktop, from the vendored source archive
# into <out dir>, as COPR builds it for the chroot <image> stands in for:
# rpmbuild -bb on the spec render-copr-spec.sh prints, in an <image> container
# started with --network none. The container first enables the repositories
# that chroot builds with, through enable-copr-repos.sh, and installs the
# spec's BuildRequires from them, so the build uses that chroot's Go and Rust,
# and a dependency the archive lacks fails it. check-builds-desktop.yml runs it
# daily on main.
#
# Usage: scripts/build-copr-package.sh <image> <archive> <out dir>   (needs docker)
#   <image> is fedora:latest, fedora:rawhide, quay.io/centos/centos:stream10
#   (with EPEL, for epel-10 and rhel+epel-10) or mageia:10 (with kubetail/rust
#   and kubetail/golang); <archive> is kubetail-desktop-<version>-vendored.tar.gz.
set -euo pipefail

usage="usage: build-copr-package.sh <image> <archive> <out dir>"
image="${1:?$usage}"
archive="$(realpath "${2:?$usage}")"
out_dir="${3:?$usage}"

name="$(basename "$archive")"
if [[ ! "$name" =~ ^kubetail-desktop-(.+)-vendored\.tar\.gz$ ]]; then
  echo "not a kubetail-desktop vendored source archive: $name" >&2
  exit 1
fi
version="${BASH_REMATCH[1]}"
scripts="$(cd "$(dirname "$0")" && pwd)"

# The name of the container that installs the BuildRequires, and of the image
# committed from it.
builder="kubetail-desktop-copr-build"
# rpmbuild's tree, in a directory of this machine, as this user, rather than in
# the container's own layer, which a Docker VM may keep small.
work="$(mktemp -d)"
trap 'docker rm -f "$builder" >/dev/null 2>&1; docker rmi -f "$builder" >/dev/null 2>&1; rm -rf "$work"' EXIT

mkdir "$work"/{SPECS,SOURCES,home,tmp}
bash "$scripts/render-copr-spec.sh" "$version" "$archive" >"$work/SPECS/kubetail-desktop.spec"
# The spec's Source0, by the name rpmbuild looks for.
cp "$archive" "$work/SOURCES/$name"

# The chroot's repositories first, then the spec's BuildRequires from them.
# rpmspec lists them on Fedora's dnf5 and the others' dnf4 alike.
docker run --name "$builder" -v "$work/SPECS:/specs:ro" -v "$scripts:/scripts:ro" "$image" bash -euo pipefail -c '
  bash /scripts/enable-copr-repos.sh
  dnf install -y rpm-build
  mapfile -t requires < <(rpmspec -q --buildrequires /specs/kubetail-desktop.spec)
  dnf install -y "${requires[@]}"'
docker commit "$builder" "$builder" >/dev/null

docker run --rm --network none --user "$(id -u):$(id -g)" \
  -v "$work:/build" \
  -e HOME=/build/home -e TMPDIR=/build/tmp -e GOPROXY=off \
  "$builder" rpmbuild -bb --define "_topdir /build" /build/SPECS/kubetail-desktop.spec

mkdir -p "$out_dir"
cp "$work"/RPMS/*/kubetail-desktop-*.rpm "$out_dir/"
