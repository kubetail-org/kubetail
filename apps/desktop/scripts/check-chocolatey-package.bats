#!/usr/bin/env bats

# Only the arguments: the rest needs Windows, Chocolatey and an administrator,
# and the Chocolatey jobs of check-builds-desktop.yml and
# publish-desktop-chocolatey.yml run it there.

check() {
  run bash "$(dirname "$BATS_TEST_FILENAME")/check-chocolatey-package.sh" "$@"
}

@test "more than one argument fails with the usage" {
  check packages more
  [ "$status" -eq 1 ]
  [[ "$output" == "usage: check-chocolatey-package.sh [<source>]" ]]
}

@test "a source that is not a directory fails" {
  check "$BATS_TEST_TMPDIR/missing"
  [ "$status" -eq 1 ]
  [[ "$output" == "not a directory: $BATS_TEST_TMPDIR/missing" ]]
}
