#!/usr/bin/env bats

setup() {
  # shellcheck source=scripts/lib/ml-dsa-testing.bash
  . "$(dirname "$BATS_TEST_FILENAME")/lib/ml-dsa-testing.bash"
  ml_dsa_skip_unless_supported
  dir=$BATS_TEST_TMPDIR
  scripts="$(dirname "$BATS_TEST_FILENAME")"
  release_test_keys "$dir" previous
  export KUBETAIL_RELEASE_KEYS="$dir/release-keys.json"
}

# release <tag>: a CLI release of one binary, signed by the current pair, in
# $dir/<tag>.
release() {
  mkdir -p "$dir/$1"
  printf bytes >"$dir/$1/kubetail-linux-amd64"
  bash "$scripts/write-release-checksums.sh" "$1" "$dir/$1"
}

verify() {
  run bash "$scripts/verify-release-statement.sh" "$@"
}

@test "a signed final passes with no file named" {
  release cli/v1.0.0
  verify cli/v1.0.0 "$dir/cli/v1.0.0"
  [ "$status" -eq 0 ]
  [ "$output" = "SHA512SUMS: OK" ]
}

@test "verify_release_statement_refuses_signatures_made_for_another_tag" {
  release cli/v1.0.0
  verify cli/v1.1.0 "$dir/cli/v1.0.0"
  [ "$status" -eq 1 ]
  [[ "$output" == *"not one release key pair's signatures for cli/v1.1.0"* ]]
}

@test "verify_release_statement_refuses_a_SHA512SUMS_changed_after_signing" {
  release cli/v1.0.0
  echo "0000  extra" >>"$dir/cli/v1.0.0/SHA512SUMS"
  verify cli/v1.0.0 "$dir/cli/v1.0.0"
  [ "$status" -eq 1 ]
}

@test "verify_release_statement_refuses_a_release_with_no_SHA512SUMS_or_signature" {
  for file in SHA512SUMS SHA512SUMS.sig SHA512SUMS.p384.sig; do
    rm -rf "$dir/cli/v1.0.0"
    release cli/v1.0.0
    rm "$dir/cli/v1.0.0/$file"
    verify cli/v1.0.0 "$dir/cli/v1.0.0"
    [ "$status" -ne 0 ]
    [[ "$output" != *OK* ]]
  done
}

@test "verify_release_statement_refuses_a_tag_that_is_not_a_release_tag" {
  release cli/v1.0.0
  verify dashboard/v1.0.0 "$dir/cli/v1.0.0"
  [ "$status" -eq 1 ]
  verify cli/v1.0.0
  [ "$status" -eq 2 ]
}
