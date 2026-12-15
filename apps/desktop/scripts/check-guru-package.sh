#!/usr/bin/env bash
# Installs both GURU packages in gentoo/stage3, as a Gentoo user does:
# dev-util/kubetail-desktop-bin from a .deb, then dev-util/kubetail-desktop
# built from the vendored source archive. Each joins a clone of GURU's dev
# branch, its file in DISTDIR and a Manifest generated from it: the -bin
# ebuild from .github/ci-config/guru/kubetail-desktop-bin/, the source one as
# render-guru-ebuild.sh prints it. pkgcheck scans each as
# publish-desktop-guru.yml scans it, and emerge installs each with the testing
# keyword. Each program a package installs must find every library it links,
# each package must install the channel's marker naming it, and the two
# must install the same files outside /usr/share/doc, whose directory Portage
# names after the version. check-builds-desktop.yml runs it daily on main.
#
# Emerge takes the dependencies from Gentoo's binary package host, signed,
# since building WebKitGTK from source takes hours. The host builds for
# stable, on systemd, and uses a binary only where its USE flags match, so
# the container runs systemd's stage3 and desktop profile, with the keyring
# flag the host's WebKitGTK has. Only the two packages and the Go they need
# take the testing keyword.
#
# A Gentoo version has no SemVer prerelease, so the packages' is the files'
# without one (0.0.0-g<sha> is 0.0.0). The .deb goes in DISTDIR under that
# version, and the archive is packed again under it, the names the ebuilds'
# SRC_URI and S expect.
#
# Usage: scripts/check-guru-package.sh <deb> <archive>   (needs docker and git)
#   <deb> is kubetail-desktop-<version>-linux-<amd64|arm64>.deb, for this
#   machine's architecture, and <archive> kubetail-desktop-<version>-vendored.tar.gz.
set -euo pipefail

usage="usage: check-guru-package.sh <deb> <archive>"
deb="$(realpath "${1:?$usage}")"
archive="$(realpath "${2:?$usage}")"
name="$(basename "$deb")"
if [[ ! "$name" =~ ^kubetail-desktop-(([0-9]+\.[0-9]+\.[0-9]+)([-+].*)?)-linux-(amd64|arm64)\.deb$ ]]; then
  echo "not a kubetail-desktop .deb: $name" >&2
  exit 1
fi
version="${BASH_REMATCH[1]}"
pv="${BASH_REMATCH[2]}"
arch="${BASH_REMATCH[4]}"
if [ "$(basename "$archive")" != "kubetail-desktop-$version-vendored.tar.gz" ]; then
  echo "not the vendored source archive of $version: $(basename "$archive")" >&2
  exit 1
fi

package_dir="$(cd "$(dirname "$0")/../../.." && pwd)/.github/ci-config/guru"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
git clone --quiet --depth 1 --branch dev --single-branch https://github.com/gentoo/guru.git "$work/guru"
cp -R "$package_dir/kubetail-desktop-bin" "$work/"
mkdir "$work/kubetail-desktop"
cp "$package_dir/kubetail-desktop/metadata.xml" "$work/kubetail-desktop/"
bash "$(dirname "$0")/render-guru-ebuild.sh" "$archive" >"$work/kubetail-desktop/kubetail-desktop.ebuild"

# Mounted read-only and copied in, so nothing root writes is left on this
# machine.
# shellcheck disable=SC2016 # expanded by the container's shell
docker run --rm \
  -v "$work:/in:ro" -v "$deb:/package.deb:ro" -v "$archive:/archive.tar.gz:ro" \
  -e VERSION="$version" -e PV="$pv" -e ARCH="$arch" \
  gentoo/stage3:systemd bash -c '
    set -euo pipefail
    emerge-webrsync --quiet
    eselect profile set "default/linux/$ARCH/23.0/desktop/systemd"
    getuto
    export FEATURES="getbinpkg binpkg-request-signature"
    emerge --oneshot --quiet dev-util/pkgcheck

    cp -R /in/guru /var/db/repos/guru
    # Once /etc/portage/repos.conf exists, pkgcheck reads only it, so it
    # needs the gentoo repo that stage3 defines in portage'\''s defaults.
    mkdir -p /etc/portage/repos.conf
    cp /usr/share/portage/config/repos.conf /etc/portage/repos.conf/gentoo.conf
    printf "[guru]\nlocation = /var/db/repos/guru\n" >/etc/portage/repos.conf/guru.conf
    mkdir -p /etc/portage/package.accept_keywords
    printf "%s ~$ARCH\n" dev-util/kubetail-desktop-bin dev-util/kubetail-desktop dev-lang/go \
      >/etc/portage/package.accept_keywords/kubetail-desktop
    mkdir -p /etc/portage/package.use
    echo "net-libs/webkit-gtk keyring" >/etc/portage/package.use/kubetail-desktop

    distdir="$(portageq envvar DISTDIR)"
    mkdir -p "$distdir"
    # The Manifest names every architecture'\''s .deb, so this one stands in
    # for both: emerge reads only this architecture'\''s.
    for deb_arch in amd64 arm64; do
      cp /package.deb "$distdir/kubetail-desktop-$PV-linux-$deb_arch.deb"
    done
    mkdir /tmp/src
    tar -C /tmp/src -xzf /archive.tar.gz
    if [ "$VERSION" != "$PV" ]; then
      mv "/tmp/src/kubetail-desktop-$VERSION" "/tmp/src/kubetail-desktop-$PV"
    fi
    tar -C /tmp/src -czf "$distdir/kubetail-desktop-$PV-vendored.tar.gz" "kubetail-desktop-$PV"

    for package in kubetail-desktop-bin kubetail-desktop; do
      pkg="/var/db/repos/guru/dev-util/$package"
      rm -rf "$pkg"
      mkdir -p "$pkg"
      cp "/in/$package/metadata.xml" "$pkg/"
      cp "/in/$package/$package.ebuild" "$pkg/$package-$PV.ebuild"
      (cd "$pkg" && ebuild "$package-$PV.ebuild" manifest && pkgcheck scan -v --exit warning)
    done

    # files <package>: the files and links it installed, outside /usr/share/doc.
    files() {
      awk '\''$1 == "obj" || $1 == "sym" {print $2}'\'' /var/db/pkg/dev-util/"$1"-"$PV"/CONTENTS |
        grep -v "^/usr/share/doc/" | sort
    }

    status=0
    for package in kubetail-desktop-bin kubetail-desktop; do
      # Building WebKitGTK outlasts the job, so fail on a plan that would.
      plan="$(emerge --pretend --verbose --color n "=dev-util/$package-$PV")"
      echo "$plan"
      if grep -q "^\[ebuild.* net-libs/webkit-gtk-" <<<"$plan"; then
        echo "$package: the binary host has no WebKitGTK with these USE flags" >&2
        exit 1
      fi
      emerge --quiet "=dev-util/$package-$PV"
      for program in \
        /usr/bin/kubetail-desktop \
        /usr/bin/kubetail-local-server \
        /usr/lib/kubetail-desktop/bwrap \
        /usr/lib/kubetail-desktop/pasta; do
        if [ ! -x "$program" ]; then
          echo "$package: $program: not installed" >&2
          status=1
          continue
        fi
        # Only a missing library fails the check, whatever ldd exits: it fails
        # on a binary that is not dynamic.
        if ldd "$program" 2>&1 | grep "not found" >&2; then
          echo "$package: $program links what this system lacks" >&2
          status=1
        fi
      done
      # Tells the app a package manager owns this install.
      marker=/usr/lib/kubetail-desktop/install-channel
      if [ "$(stat -c %a "$marker")" != 644 ] || ! echo "guru:dev-util/$package" | diff - "$marker"; then
        echo "$package: $marker is not a mode-0644 file holding the line guru:dev-util/$package" >&2
        status=1
      fi
      files "$package" >"/tmp/$package.files"
      # Each blocks the other.
      emerge --quiet --unmerge "dev-util/$package"
    done

    if ! diff -u /tmp/kubetail-desktop-bin.files /tmp/kubetail-desktop.files; then
      echo "kubetail-desktop-bin and kubetail-desktop install different files" >&2
      status=1
    fi
    exit "$status"
  '
