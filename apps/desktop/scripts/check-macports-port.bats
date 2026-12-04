#!/usr/bin/env bats

# Only the arguments: the rest needs macOS, MacPorts and sudo, and
# check-builds-desktop.yml runs it there.

check() {
  run bash "$(dirname "$BATS_TEST_FILENAME")/check-macports-port.sh" "$@"
}

@test "a variant other than +universal fails with the usage" {
  for variants in universal +debug "+universal +debug"; do
    check 1.2.3 kubetail-desktop-1.2.3-vendored.tar.gz "$variants"
    [ "$status" -eq 1 ]
    [[ "$output" == "usage: check-macports-port.sh <version> <archive> [+universal]" ]]
  done
}

@test "a missing archive fails with the usage" {
  check 1.2.3
  [ "$status" -ne 0 ]
  [[ "$output" == *"usage: check-macports-port.sh <version> <archive> [+universal]"* ]]
}
