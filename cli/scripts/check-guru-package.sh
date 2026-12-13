#!/usr/bin/env bash
# Builds and installs the CLI's GURU ebuild from the vendored source archive,
# as a Gentoo user does, in gentoo/stage3. The ebuild render-guru-ebuild.sh
# prints replaces dev-util/kubetail's ebuilds in a clone of GURU's dev branch,
# with the archive in DISTDIR and a Manifest generated from it. pkgcheck scans
# the package as publish-cli-guru.yml scans it, emerge builds and installs it
# with the testing keyword, kubetail --version must print its version, and
# kubetail version must name the GURU package as its install channel.
# check-builds-cli.yml runs it daily on main.
#
# A Gentoo version has no SemVer prerelease, so the package's is the archive's
# without one (0.0.0-g<sha> is 0.0.0). The archive is packed again under that
# version, the name the ebuild's SRC_URI and S expect.
#
# Usage: cli/scripts/check-guru-package.sh <archive>   (needs docker and git)
#   <archive> is kubetail-<version>-vendored.tar.gz.
set -euo pipefail

archive="$(realpath "${1:?usage: check-guru-package.sh <archive>}")"
name="$(basename "$archive")"
if [[ ! "$name" =~ ^kubetail-(([0-9]+\.[0-9]+\.[0-9]+)([-+].*)?)-vendored\.tar\.gz$ ]]; then
  echo "not a kubetail vendored source archive: $name" >&2
  exit 1
fi
version="${BASH_REMATCH[1]}"
pv="${BASH_REMATCH[2]}"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
git clone --quiet --depth 1 --branch dev --single-branch https://github.com/gentoo/guru.git "$work/guru"
bash "$(dirname "$0")/render-guru-ebuild.sh" "$archive" >"$work/kubetail.ebuild"

# Mounted read-only and copied in, so nothing root writes is left on this
# machine.
# shellcheck disable=SC2016 # expanded by the container's shell
docker run --rm \
  -v "$work:/in:ro" -v "$archive:/archive.tar.gz:ro" \
  -v "$(cd "$(dirname "$0")" && pwd)/check-install-channel.sh:/check-install-channel.sh:ro" \
  -e VERSION="$version" -e PV="$pv" \
  gentoo/stage3 bash -c '
    set -euo pipefail
    emerge-webrsync --quiet
    emerge --oneshot --quiet dev-util/pkgcheck

    cp -R /in/guru /var/db/repos/guru
    # Once /etc/portage/repos.conf exists, pkgcheck reads only it, so it
    # needs the gentoo repo that stage3 defines in portage'\''s defaults.
    mkdir -p /etc/portage/repos.conf
    cp /usr/share/portage/config/repos.conf /etc/portage/repos.conf/gentoo.conf
    printf "[guru]\nlocation = /var/db/repos/guru\n" >/etc/portage/repos.conf/guru.conf
    pkg=/var/db/repos/guru/dev-util/kubetail
    rm -f "$pkg"/*.ebuild "$pkg/Manifest"
    cp /in/kubetail.ebuild "$pkg/kubetail-$PV.ebuild"

    mkdir /tmp/src
    tar -C /tmp/src -xzf /archive.tar.gz
    if [ "$VERSION" != "$PV" ]; then
      mv "/tmp/src/kubetail-$VERSION" "/tmp/src/kubetail-$PV"
    fi
    distdir="$(portageq envvar DISTDIR)"
    mkdir -p "$distdir"
    tar -C /tmp/src -czf "$distdir/kubetail-$PV-vendored.tar.gz" "kubetail-$PV"

    cd "$pkg"
    ebuild "kubetail-$PV.ebuild" manifest
    pkgcheck scan -v --exit warning
    ACCEPT_KEYWORDS="~$(portageq envvar ARCH)" emerge --quiet "=dev-util/kubetail-$PV"
    kubetail --version | tee /dev/stderr | grep -qF "$PV"
    sh /check-install-channel.sh guru:dev-util/kubetail kubetail
  '
