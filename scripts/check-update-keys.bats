#!/usr/bin/env bats

setup() {
  # shellcheck source=scripts/lib/ml-dsa-testing.bash
  . "$(dirname "$BATS_TEST_FILENAME")/lib/ml-dsa-testing.bash"
  ml_dsa_skip_unless_supported
  dir=$BATS_TEST_TMPDIR
  script="$(dirname "$BATS_TEST_FILENAME")/check-update-keys.sh"
  update_test_pair "$dir" a
  update_test_pair "$dir" b
  update_test_pair "$dir" c
  update_test_keys "$dir" a b
}

check() {
  run bash "$script" "$dir/update-keys.json"
}

# set_field <jq path> <value>: changes one field of update-keys.json.
set_field() {
  update_test_edit_keys "$dir" --arg v "$2" "$1 = \$v"
}

@test "a well-formed file passes" {
  check
  [ "$status" -eq 0 ]

  update_test_keys "$dir" a b c
  check
  [ "$status" -eq 0 ]
}

@test "check_update_keys_refuses_placeholders" {
  set_field '.pairs[1].ml_dsa_87' ""
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"has no ml_dsa_87 key in pair 2"* ]]
}

@test "the committed update-keys.json passes" {
  committed="$(dirname "$BATS_TEST_FILENAME")/../apps/desktop/src-tauri/update-keys.json"
  run bash "$script" "$committed"
  [ "$status" -eq 0 ]
}

@test "fewer than two pairs fail" {
  update_test_keys "$dir" a
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"lists 1 pairs, not at least two"* ]]

  update_test_edit_keys "$dir" '.pairs = []'
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"lists 0 pairs, not at least two"* ]]
}

@test "a file with no list of pairs fails" {
  for filter in 'del(.pairs)' '.pairs = {}'; do
    update_test_keys "$dir" a b
    update_test_edit_keys "$dir" "$filter"
    check
    [ "$status" -eq 1 ]
    [[ "$output" == *"has no list of pairs"* ]]
  done
}

@test "an ECDSA P-384 key in an ml_dsa_87 field fails" {
  set_field '.pairs[1].ml_dsa_87' "$(ml_dsa_test_der64 "$dir/b.p384.pub.pem")"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"is not an ML-DSA-87 key"* ]]
}

@test "a P-256 key in an ecdsa_p384 field fails" {
  ecdsa_test_key "$dir" p256 P-256
  set_field '.pairs[0].ecdsa_p384' "$(ml_dsa_test_der64 "$dir/p256.pub.pem")"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"is not an ECDSA P-384 key"* ]]
}

@test "check_update_keys_refuses_a_key_shared_between_pairs" {
  update_test_keys "$dir" a b c
  set_field '.pairs[2].ecdsa_p384' "$(ml_dsa_test_der64 "$dir/a.p384.pub.pem")"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"holds one key in pairs 1 and 3"* ]]

  update_test_keys "$dir" a b
  update_test_edit_keys "$dir" '.pairs[1] = .pairs[0]'
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"holds one key in pairs 1 and 2"* ]]
}

@test "unknown fields fail" {
  set_field .current x
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"unknown fields: current"* ]]

  update_test_keys "$dir" a b
  set_field '.pairs[0].ed25519' x
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"unknown pair fields: ed25519"* ]]
}

@test "a file that is not a JSON object fails" {
  echo '[]' >"$dir/update-keys.json"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"is not a JSON object"* ]]
}
