#!/usr/bin/env bash
# Prepares the kubetail-cli source package of ppa:kubetail/kubetail for one
# Ubuntu series from the vendored source archive. Into <out dir> it puts the
# archive repacked as kubetail-cli_<upstream>.orig.tar.xz, and the archive
# unpacked, with a debian/ rendered from
# .github/ci-config/launchpad/kubetail-cli/. It prints the unpacked tree's
# path. The caller builds it there: publish-cli-launchpad.yml with
# `debuild -S`, build-launchpad-package.sh with `dpkg-buildpackage -b`.
#
# Usage: cli/scripts/build-launchpad-source.sh <archive> <series> <out dir>
#   <archive> is kubetail-<version>-vendored.tar.gz. DEBIAN_REVISION
#   (default 1), DEBFULLNAME and DEBEMAIL (default the maintainer) go in
#   debian/changelog. (needs GNU tar, xz and envsubst)
set -euo pipefail

usage="usage: build-launchpad-source.sh <archive> <series> <out dir>"
archive="${1:?$usage}"
series="${2:?$usage}"
out_dir="${3:?$usage}"

name="$(basename "$archive")"
if [[ ! "$name" =~ ^kubetail-(.+)-vendored\.tar\.gz$ ]]; then
  echo "not a kubetail vendored source archive: $name" >&2
  exit 1
fi
version="${BASH_REMATCH[1]}"
# dpkg sorts `~` before anything, so a SemVer pre-release sorts before its
# final. The PPA takes finals alone, which hold no `-`, so this maps only the
# versions CI builds.
upstream="${version//-/\~}"

case "$series" in
  jammy | noble) architectures="amd64 arm64 armhf" ;;
  *) architectures="any" ;;
esac

template_dir="$(dirname "$0")/../../.github/ci-config/launchpad/kubetail-cli"
tree="$out_dir/kubetail-cli-$version"
debian="$tree/debian"

rm -rf "$tree" "$out_dir/kubetail-$version"
mkdir -p "$out_dir"
tar -xzf "$archive" -C "$out_dir"
mv "$out_dir/kubetail-$version" "$tree"

# Every series' upload shares this file, so the same archive must give the
# same bytes each time it is repacked.
tar -C "$out_dir" --format=gnu --sort=name --mtime=@0 \
  --owner=0 --group=0 --numeric-owner \
  -cf - "kubetail-cli-$version" | xz -T1 >"$out_dir/kubetail-cli_$upstream.orig.tar.xz"

mkdir "$debian"
cp -r "$template_dir"/{copyright,source} "$debian/"
# shellcheck disable=SC2016 # envsubst's list of variables to expand
VERSION="$version" envsubst '${VERSION}' <"$template_dir/rules.tmpl" >"$debian/rules"
chmod +x "$debian/rules"

# The archive's go line, which Launchpad waits for the PPA's Go to reach.
go_version="$(sed -n 's/^go //p' "$tree/cli/go.mod")"
# shellcheck disable=SC2016 # envsubst's list of variables to expand
GO_VERSION="$go_version" ARCHITECTURES="$architectures" envsubst '${GO_VERSION} ${ARCHITECTURES}' \
  <"$template_dir/control.tmpl" >"$debian/control"

cat >"$debian/changelog" <<CHANGELOG
kubetail-cli ($upstream-${DEBIAN_REVISION:-1}~${series}1) $series; urgency=medium

  * Initial release for $series.

 -- ${DEBFULLNAME:-Andres Morey} <${DEBEMAIL:-andres@kubetail.com}>  $(date -R)
CHANGELOG

echo "$tree"
