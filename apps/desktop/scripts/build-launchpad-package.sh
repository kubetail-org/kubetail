#!/usr/bin/env bash
# Builds the PPA's kubetail-desktop package from the vendored source archive
# into <out dir>, as Launchpad builds it: on Ubuntu 24.04, the oldest series
# the PPA builds for, dpkg-buildpackage on the tree build-launchpad-source.sh
# prepares, in a container started with --network none. The container installs
# the Build-Depends before its network goes, so a dependency the archive lacks
# fails the build. check-packages-desktop.yml runs it on each push to main.
#
# Usage: scripts/build-launchpad-package.sh <archive> <out dir>   (needs docker)
#   <archive> is kubetail-desktop-<version>-vendored.tar.gz.
set -euo pipefail

usage="usage: build-launchpad-package.sh <archive> <out dir>"
archive="$(realpath "${1:?$usage}")"
out_dir="${2:?$usage}"

image="kubetail-desktop-launchpad-build"
# The build runs in a directory of this machine, as this user, rather than in
# the container's own layer, which a Docker VM may keep small.
work="$(mktemp -d)"
tree="$(bash "$(dirname "$0")/build-launchpad-source.sh" "$archive" noble "$work")"
tree="/build/$(basename "$tree")"

# The PPA depends on ppa:longsleep/golang-backports for its Go, so this
# container takes it from there too.
container="$(docker create -v "$work:/build:ro" -w "$tree" ubuntu:24.04 bash -euo pipefail -c '
  export DEBIAN_FRONTEND=noninteractive
  apt-get update
  apt-get install -y --no-install-recommends software-properties-common gpg-agent dpkg-dev
  add-apt-repository -y ppa:longsleep/golang-backports
  apt-get build-dep -y ./')"
trap 'docker rm -f "$container" >/dev/null; docker rmi -f "$image" >/dev/null 2>&1; rm -rf "$work"' EXIT
docker start -a "$container"
docker commit "$container" "$image" >/dev/null

docker run --rm --network none --user "$(id -u):$(id -g)" \
  -v "$work:/build" -w "$tree" -e HOME=/build/home \
  "$image" dpkg-buildpackage -b -us -uc

mkdir -p "$out_dir"
cp "$work"/kubetail-desktop_*.deb "$out_dir/"
