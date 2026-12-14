#!/usr/bin/env bats

# Each test runs the script on a stand-in vendored source archive that holds
# only what it reads: the server's go.mod and the .deb's maintainer scripts.
# The paths are relative to the scratch directory, since Git for Windows' tar
# reads a drive letter as a remote host.
setup() {
  command -v envsubst >/dev/null || skip "needs envsubst"
  script="$(cd "$(dirname "$BATS_TEST_FILENAME")" && pwd)/build-launchpad-source.sh"
  cd "$BATS_TEST_TMPDIR"
}

# archive <version>: writes kubetail-desktop-<version>-vendored.tar.gz.
archive() {
  local tree="src/kubetail-desktop-$1/apps/desktop"
  mkdir -p "src/kubetail-desktop-$1/local-server" "$tree/src-tauri/linux"
  printf 'module github.com/kubetail-org/kubetail/local-server\n\ngo 1.27.2\n\ntoolchain go1.27.3\n' \
    >"src/kubetail-desktop-$1/local-server/go.mod"
  printf '#!/bin/sh\necho postinst\n' >"$tree/src-tauri/linux/postinst.sh"
  printf '#!/bin/sh\necho prerm\n' >"$tree/src-tauri/linux/prerm.sh"
  (cd src && tar -czf "../kubetail-desktop-$1-vendored.tar.gz" "kubetail-desktop-$1")
}

build() {
  run bash "$script" "$@"
}

# has <file> <ERE>: a line of the file matches, up to trailing space.
has() {
  grep -qE "^$2[[:space:]]*\$" "$1"
}

@test "it prints the unpacked tree and puts the archive beside it as the orig tarball" {
  archive 1.2.3
  build kubetail-desktop-1.2.3-vendored.tar.gz noble out
  [ "$status" -eq 0 ]
  [ "$output" = "out/kubetail-desktop-1.2.3" ]
  cmp -s kubetail-desktop-1.2.3-vendored.tar.gz out/kubetail-desktop_1.2.3.orig.tar.gz
  [ -f out/kubetail-desktop-1.2.3/local-server/go.mod ]
}

@test "it renders debian/ from the templates and the .deb's maintainer scripts" {
  archive 1.2.3
  build kubetail-desktop-1.2.3-vendored.tar.gz noble out
  [ "$status" -eq 0 ]
  debian=out/kubetail-desktop-1.2.3/debian
  for f in changelog control copyright kubetail-desktop.desktop kubetail-desktop.postinst \
    kubetail-desktop.prerm rules source/format; do
    [ -f "$debian/$f" ]
  done
  [ "$(cat "$debian/kubetail-desktop.postinst")" = $'#!/bin/sh\necho postinst' ]
  [ "$(cat "$debian/kubetail-desktop.prerm")" = $'#!/bin/sh\necho prerm' ]
}

@test "the control file builds with Go at least as new as the archive's go line" {
  archive 1.2.3
  build kubetail-desktop-1.2.3-vendored.tar.gz noble out
  [ "$status" -eq 0 ]
  has out/kubetail-desktop-1.2.3/debian/control '[[:space:]]+golang-[0-9.]+-go \(>= 1\.27\.2\),'
}

@test "the control file keeps the substitution variables dpkg fills" {
  archive 1.2.3
  build kubetail-desktop-1.2.3-vendored.tar.gz noble out
  [ "$status" -eq 0 ]
  grep -qF 'Depends: ${shlibs:Depends}, ${misc:Depends}' out/kubetail-desktop-1.2.3/debian/control
}

@test "the changelog names the version, series and maintainer" {
  archive 1.2.3
  build kubetail-desktop-1.2.3-vendored.tar.gz noble out
  [ "$status" -eq 0 ]
  changelog=out/kubetail-desktop-1.2.3/debian/changelog
  [ "$(head -n 1 "$changelog")" = "kubetail-desktop (1.2.3-1~noble1) noble; urgency=medium" ]
  has "$changelog" '  \* Kubetail Desktop 1\.2\.3\.'
  has "$changelog" ' -- Andres Morey <andres@kubetail\.com>  .+'
}

@test "DEBIAN_REVISION, DEBFULLNAME and DEBEMAIL go in the changelog" {
  archive 1.2.3
  DEBIAN_REVISION=2 DEBFULLNAME="Kubetail Bot" DEBEMAIL=bot@kubetail.com \
    build kubetail-desktop-1.2.3-vendored.tar.gz jammy out
  [ "$status" -eq 0 ]
  changelog=out/kubetail-desktop-1.2.3/debian/changelog
  [ "$(head -n 1 "$changelog")" = "kubetail-desktop (1.2.3-2~jammy1) jammy; urgency=medium" ]
  has "$changelog" ' -- Kubetail Bot <bot@kubetail\.com>  .+'
}

@test "the commit version check-builds-desktop.yml builds sorts before its final" {
  archive 0.0.0-g0123456789ab
  build kubetail-desktop-0.0.0-g0123456789ab-vendored.tar.gz noble out
  [ "$status" -eq 0 ]
  [ "$output" = "out/kubetail-desktop-0.0.0-g0123456789ab" ]
  [ -f "out/kubetail-desktop_0.0.0~g0123456789ab.orig.tar.gz" ]
  [ "$(head -n 1 out/kubetail-desktop-0.0.0-g0123456789ab/debian/changelog)" = \
    "kubetail-desktop (0.0.0~g0123456789ab-1~noble1) noble; urgency=medium" ]
}

@test "a second run replaces the tree" {
  archive 1.2.3
  build kubetail-desktop-1.2.3-vendored.tar.gz noble out
  [ "$status" -eq 0 ]
  touch out/kubetail-desktop-1.2.3/stale
  build kubetail-desktop-1.2.3-vendored.tar.gz noble out
  [ "$status" -eq 0 ]
  [ ! -e out/kubetail-desktop-1.2.3/stale ]
}

@test "a file that is not a vendored source archive fails" {
  printf 'x\n' >kubetail-desktop-1.2.3-linux-amd64.deb
  build kubetail-desktop-1.2.3-linux-amd64.deb noble out
  [ "$status" -eq 1 ]
  [ "$output" = "not a kubetail-desktop vendored source archive: kubetail-desktop-1.2.3-linux-amd64.deb" ]
  [ ! -e out ]
}

@test "a missing argument fails with the usage" {
  archive 1.2.3
  build kubetail-desktop-1.2.3-vendored.tar.gz noble
  [ "$status" -ne 0 ]
  [[ "$output" == *"usage: build-launchpad-source.sh <archive> <series> <out dir>"* ]]
}
