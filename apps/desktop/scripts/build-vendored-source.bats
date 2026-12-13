#!/usr/bin/env bats

# The archive's build needs Go, Cargo and the built webview, so
# check-builds-desktop.yml checks it. These test the VERSION check before it,
# on a copy of the script in a scratch repo with no webview, where a version
# that passes stops at the missing webview.
setup() {
  repo="$BATS_TEST_TMPDIR/repo"
  mkdir -p "$repo/apps/desktop/scripts"
  cp "$(dirname "$BATS_TEST_FILENAME")/build-vendored-source.sh" "$repo/apps/desktop/scripts/"
  git -C "$repo" init -q
}

build() {
  run bash "$repo/apps/desktop/scripts/build-vendored-source.sh" "$BATS_TEST_TMPDIR/out"
}

@test "a SemVer version passes the check" {
  for version in 1.2.3 0.0.0 10.20.30 1.2.3-rc.1 0.0.0-g0123456789ab 1.0.0-0 \
    1.2.3-alpha-1.x 1.2.3-0a 1.2.3+build.5 1.2.3-rc.1+20261204.sha-abc; do
    VERSION="$version" build
    [ "$status" -eq 1 ]
    # The script's path to the repo may be spelled otherwise, as on Windows.
    [[ "$output" == "no webview in "*"/apps/desktop/dist: run make build-desktop-webview" ]]
  done
}

@test "a version that is not SemVer fails" {
  for version in 1.2 v1.2.3 01.2.3 1.02.3 1.2.3-01 1.2.3- 1.2.3-rc..1 1.2.3-rc_1 \
    1.2.3+ 1.2.3+a..b 1.2.3_rc '1.2.3 ' $'1.2.3\nmain'; do
    VERSION="$version" build
    [ "$status" -eq 1 ]
    [ "$output" = "VERSION \"$version\" is not SemVer: want <x>.<y>.<z>[-<prerelease>][+<build>]" ]
  done
  [ ! -e "$BATS_TEST_TMPDIR/out" ]
}

@test "no VERSION fails" {
  VERSION= build
  [ "$status" -ne 0 ]
  [[ "$output" == *"VERSION is required"* ]]
}

@test "no out dir fails with the usage" {
  VERSION=1.2.3 run bash "$repo/apps/desktop/scripts/build-vendored-source.sh"
  [ "$status" -ne 0 ]
  [[ "$output" == *"usage: build-vendored-source.sh <out dir>"* ]]
}
