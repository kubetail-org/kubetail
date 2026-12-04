#!/usr/bin/env bash
# Prepares the kubetail-desktop source package of ppa:kubetail/kubetail for one
# Ubuntu series from the vendored source archive. Into <out dir> it puts the
# archive, unchanged, as kubetail-desktop_<upstream>.orig.tar.gz, and the
# archive unpacked, with a debian/ rendered from
# .github/ci-config/launchpad-desktop/ and the .deb's maintainer scripts. It
# prints the unpacked tree's path. The caller builds it there:
# publish-desktop-launchpad.yml with `debuild -S`, build-launchpad-package.sh
# with `dpkg-buildpackage -b`.
#
# Usage: scripts/build-launchpad-source.sh <archive> <series> <out dir>
#   <archive> is kubetail-desktop-<version>-vendored.tar.gz. DEBIAN_REVISION
#   (default 1), DEBFULLNAME and DEBEMAIL (default the maintainer) go in
#   debian/changelog. (needs GNU tar and envsubst)
set -euo pipefail

usage="usage: build-launchpad-source.sh <archive> <series> <out dir>"
archive="${1:?$usage}"
series="${2:?$usage}"
out_dir="${3:?$usage}"

name="$(basename "$archive")"
if [[ ! "$name" =~ ^kubetail-desktop-(.+)-vendored\.tar\.gz$ ]]; then
  echo "not a kubetail-desktop vendored source archive: $name" >&2
  exit 1
fi
version="${BASH_REMATCH[1]}"
# dpkg sorts `~` before anything, so a SemVer pre-release sorts before its
# final. The PPA takes finals alone, which hold no `-`, so this maps only the
# versions CI builds. The `~` sits in a variable, since bash 3.2 keeps the
# backslash of a `\~` replacement.
tilde='~'
upstream="${version//-/$tilde}"

template_dir="$(dirname "$0")/../../../.github/ci-config/launchpad-desktop"
tree="$out_dir/kubetail-desktop-$version"
debian="$tree/debian"
linux="$tree/apps/desktop/src-tauri/linux"

rm -rf "$tree"
mkdir -p "$out_dir"
cp "$archive" "$out_dir/kubetail-desktop_$upstream.orig.tar.gz"
tar -xzf "$archive" -C "$out_dir"

mkdir "$debian"
cp -r "$template_dir"/{rules,copyright,kubetail-desktop.desktop,source} "$debian/"
cp "$linux/postinst.sh" "$debian/kubetail-desktop.postinst"
cp "$linux/prerm.sh" "$debian/kubetail-desktop.prerm"

# The archive's go line, which Launchpad waits for the PPA's Go to reach.
go_version="$(sed -n 's/^go //p' "$tree/apps/desktop/sidecar/go.mod")"
# shellcheck disable=SC2016 # envsubst's list of variables to expand
GO_VERSION="$go_version" envsubst '${GO_VERSION}' <"$template_dir/control.tmpl" >"$debian/control"

cat >"$debian/changelog" <<CHANGELOG
kubetail-desktop ($upstream-${DEBIAN_REVISION:-1}~${series}1) $series; urgency=medium

  * Kubetail Desktop $version.

 -- ${DEBFULLNAME:-Andres Morey} <${DEBEMAIL:-andres@kubetail.com}>  $(date -R)
CHANGELOG

echo "$tree"
