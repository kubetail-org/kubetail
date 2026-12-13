#!/usr/bin/env bats

setup() {
  # shellcheck source=scripts/lib/release-checksums.sh
  . "$(dirname "$BATS_TEST_FILENAME")/release-checksums.sh"
}

@test "a CLI or desktop release tag passes" {
  for tag in cli/v1.2.3 desktop/v0.1.0 cli/v1.2.3-rc.1; do
    run release_checksums_require_tag "$tag"
    [ "$status" -eq 0 ]
  done
}

@test "write_release_checksums_refuses_a_tag_that_is_not_a_release_tag" {
  for tag in dashboard/v1.2.3 main cli/v1.2 refs/tags/cli/v1.2.3 ''; do
    run release_checksums_require_tag "$tag"
    [ "$status" -eq 1 ]
  done
}

@test "a release tag followed by a second line fails" {
  run release_checksums_require_tag $'cli/v1.2.3\nmain'
  [ "$status" -eq 1 ]
  run release_checksums_require_tag $'cli/v1.2.3\n'
  [ "$status" -eq 1 ]
}

@test "the statement names the format, the tag and the list, then the list" {
  printf 'abc  file\n' >"$BATS_TEST_TMPDIR/SHA512SUMS"
  run release_checksums_statement cli/v1.2.3 SHA512SUMS "$BATS_TEST_TMPDIR/SHA512SUMS"
  [ "$status" -eq 0 ]
  [ "$output" = $'kubetail-release-checksums/1\ncli/v1.2.3\nSHA512SUMS\nabc  file' ]
}
