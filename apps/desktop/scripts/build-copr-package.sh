#!/usr/bin/env bash
# Builds the COPR package, kubetail-desktop, from the vendored source archive
# into <out dir>, as COPR builds it: rpmbuild -bb on the spec
# render-copr-spec.sh prints, in a Fedora container started with
# --network none. The container installs the spec's BuildRequires from dnf
# before its network goes, so the build uses Fedora's Go and Rust, and a
# dependency the archive lacks fails it. check-builds-desktop.yml runs it
# daily on main.
#
# Usage: scripts/build-copr-package.sh <archive> <out dir>   (needs docker)
#   <archive> is kubetail-desktop-<version>-vendored.tar.gz.
set -euo pipefail

archive="$(realpath "${1:?usage: build-copr-package.sh <archive> <out dir>}")"
out_dir="${2:?usage: build-copr-package.sh <archive> <out dir>}"
name="$(basename "$archive")"
if [[ ! "$name" =~ ^kubetail-desktop-(.+)-vendored\.tar\.gz$ ]]; then
  echo "not a kubetail-desktop vendored source archive: $name" >&2
  exit 1
fi
version="${BASH_REMATCH[1]}"

image="kubetail-desktop-copr-build"
# rpmbuild's tree, in a directory of this machine, as this user, rather than in
# the container's own layer, which a Docker VM may keep small.
work="$(mktemp -d)"
mkdir "$work"/{SPECS,SOURCES,home,tmp}
bash "$(dirname "$0")/render-copr-spec.sh" "$version" "$archive" >"$work/SPECS/kubetail-desktop.spec"
# The spec's Source0, by the name rpmbuild looks for.
cp "$archive" "$work/SOURCES/$name"

container="$(docker create -v "$work/SPECS:/specs:ro" fedora:latest bash -c '
  dnf install -y rpm-build dnf5-plugins &&
  dnf builddep -y /specs/kubetail-desktop.spec')"
trap 'docker rm -f "$container" >/dev/null; docker rmi -f "$image" >/dev/null 2>&1; rm -rf "$work"' EXIT
docker start -a "$container"
docker commit "$container" "$image" >/dev/null

docker run --rm --network none --user "$(id -u):$(id -g)" \
  -v "$work:/build" \
  -e HOME=/build/home -e TMPDIR=/build/tmp -e GOPROXY=off \
  "$image" rpmbuild -bb --define "_topdir /build" /build/SPECS/kubetail-desktop.spec

mkdir -p "$out_dir"
cp "$work"/RPMS/*/kubetail-desktop-*.rpm "$out_dir/"
