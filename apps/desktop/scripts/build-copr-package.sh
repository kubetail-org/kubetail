#!/usr/bin/env bash
# Builds the COPR package, kubetail-desktop, from the vendored source archive
# into <out dir>, as COPR builds it for the chroot <image> stands in for:
# rpmbuild -bb on the spec render-copr-spec.sh prints, in an <image> container
# started with --network none. The container first enables the repositories
# that chroot builds with and installs the spec's BuildRequires from them, so
# the build uses that chroot's Go and Rust, and a dependency the archive lacks
# fails it. check-builds-desktop.yml runs it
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
# Go writes its module cache read-only, and CentOS's Go fills one under
# $work/home with its FIPS 140 snapshot, so the tree is made writable first.
trap 'docker rm -f "$builder" >/dev/null 2>&1; docker rmi -f "$builder" >/dev/null 2>&1; chmod -R u+w "$work"; rm -rf "$work"' EXIT

mkdir "$work"/{SPECS,SOURCES,home,tmp}
bash "$scripts/render-copr-spec.sh" "$version" "$archive" >"$work/SPECS/kubetail-desktop.spec"
# The spec's Source0, by the name rpmbuild looks for.
cp "$archive" "$work/SOURCES/$name"

# Each chroot's repositories, as COPR sets them: epel-10 builds on CentOS
# Stream 10 with CRB and EPEL; mageia-10 also takes Rust and Go from the
# kubetail/rust and kubetail/golang COPR projects. rpmspec lists the
# BuildRequires on Fedora's dnf5 and the others' dnf4 alike.
docker run --name "$builder" -v "$work/SPECS:/specs:ro" "$image" bash -euo pipefail -c '
  . /etc/os-release
  case "$ID" in
    centos)
      dnf install -y dnf-plugins-core epel-release
      dnf config-manager --set-enabled crb
      ;;
    mageia)
      for project in rust golang; do
        cat >"/etc/yum.repos.d/copr-kubetail-$project.repo" <<EOF
[copr-kubetail-$project]
name=kubetail/$project
baseurl=https://download.copr.fedorainfracloud.org/results/kubetail/$project/mageia-$VERSION_ID-\$basearch/
gpgcheck=1
gpgkey=https://download.copr.fedorainfracloud.org/results/kubetail/$project/pubkey.gpg
EOF
      done
      ;;
  esac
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
