#!/usr/bin/env bash
# Builds Alpine's kubetail package from the vendored source archive into
# <out dir>, as Alpine's builders do: abuild on the APKBUILD
# render-alpine-apkbuild.sh prints, in an alpine:latest container started with
# --network none. The container installs abuild and the APKBUILD's
# makedepends from apk before its network goes, so the build uses Alpine's Go,
# and a dependency the archive lacks fails it. check-builds-cli.yml runs it
# daily on main.
#
# Usage: cli/scripts/build-alpine-package.sh <archive> <out dir>   (needs docker)
#   <archive> is kubetail-<version>-vendored.tar.gz.
set -euo pipefail

archive="$(realpath "${1:?usage: build-alpine-package.sh <archive> <out dir>}")"
out_dir="${2:?usage: build-alpine-package.sh <archive> <out dir>}"
name="$(basename "$archive")"
if [[ ! "$name" =~ ^kubetail-(.+)-vendored\.tar\.gz$ ]]; then
  echo "not a kubetail vendored source archive: $name" >&2
  exit 1
fi
version="${BASH_REMATCH[1]}"
# apk's pkgver cannot hold a `-`. Alpine takes finals alone, which hold none,
# so this maps only the prereleases CI builds: <x>.<y>.<z>-<p> to
# <x>.<y>.<z>_git.
pkgver="$version"
if [[ "$version" == *-* ]]; then
  pkgver="${version%%-*}_git"
fi

image="kubetail-alpine-build"
# abuild's tree, in a directory of this machine, as this user, rather than in
# the container's own layer, which a Docker VM may keep small. The APKBUILD's
# directory is testing/kubetail, as in aports.
work="$(mktemp -d)"
mkdir -p "$work"/{testing/kubetail,distfiles,packages,home,tmp}
trap 'rm -rf "$work"' EXIT

# The APKBUILD's source, by the name abuild looks for in SRCDEST, holding
# kubetail-<pkgver>/, its builddir.
source_file="$work/distfiles/kubetail-$pkgver-vendored.tar.gz"
if [ "$pkgver" = "$version" ]; then
  cp "$archive" "$source_file"
else
  tar -C "$work/tmp" -xzf "$archive"
  mv "$work/tmp/kubetail-$version" "$work/tmp/kubetail-$pkgver"
  tar -C "$work/tmp" -czf "$source_file" "kubetail-$pkgver"
  rm -rf "$work/tmp/kubetail-$pkgver"
fi
bash "$(dirname "$0")/render-alpine-apkbuild.sh" "$source_file" >"$work/testing/kubetail/APKBUILD"

# abuild signs each package and the repository index it writes, and apk checks
# each package's signature as the index is written, so the setup makes a
# throwaway key and trusts its public half. abuild-keygen -a records the key's
# name in $ABUILD_USERDIR/abuild.conf, which the build reads; SUDO= installs
# the public key as root, with no doas. The key is readable by all, for the
# build's user. The package is installed with --allow-untrusted.
packager="Kubetail CI <ci@kubetail.invalid>"
# shellcheck disable=SC2016 # expanded in the container
container="$(docker create -v "$work/testing/kubetail:/aport:ro" \
  -e ABUILD_USERDIR=/abuild -e PACKAGER="$packager" alpine:latest sh -c '
  apk add alpine-sdk &&
  SUDO= abuild-keygen -a -i -n &&
  chmod a+r /abuild/*.rsa &&
  . /aport/APKBUILD &&
  apk add $makedepends')"
trap 'docker rm -f "$container" >/dev/null; docker rmi -f "$image" >/dev/null 2>&1; rm -rf "$work"' EXIT
docker start -a "$container"
docker commit "$container" "$image" >/dev/null

docker run --rm --network none --user "$(id -u):$(id -g)" \
  -v "$work:/build" \
  -e HOME=/build/home -e TMPDIR=/build/tmp -e USER=build \
  -e ABUILD_USERDIR=/abuild -e PACKAGER="$packager" \
  -e SRCDEST=/build/distfiles -e REPODEST=/build/packages -e GOPROXY=off \
  -w /build/testing/kubetail \
  "$image" abuild

mkdir -p "$out_dir"
cp "$work"/packages/testing/*/kubetail-*.apk "$out_dir/"
