#!/usr/bin/env bats

setup() {
  # shellcheck source=scripts/lib/ml-dsa-testing.bash
  . "$(dirname "$BATS_TEST_FILENAME")/lib/ml-dsa-testing.bash"
  ml_dsa_skip_unless_supported
  dir=$BATS_TEST_TMPDIR
  script="$(dirname "$BATS_TEST_FILENAME")/check-update-keys.sh"
  update_test_pair "$dir" a
  update_test_pair "$dir" b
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
}

@test "check_update_keys_refuses_placeholders" {
  committed="$(dirname "$BATS_TEST_FILENAME")/../apps/desktop/src-tauri/update-keys.json"
  [ -z "$(jq -r '.current.ml_dsa_87' "$committed")" ] || skip "update-keys.json holds keys"
  run bash "$script" "$committed"
  [ "$status" -eq 1 ]
  [[ "$output" == *"has no current ml_dsa_87 key"* ]]
}

@test "the committed update-keys.json passes once it holds keys" {
  committed="$(dirname "$BATS_TEST_FILENAME")/../apps/desktop/src-tauri/update-keys.json"
  [ -n "$(jq -r '.current.ml_dsa_87' "$committed")" ] || skip "update-keys.json holds placeholders until task 1"
  run bash "$script" "$committed"
  [ "$status" -eq 0 ]
}

@test "a missing standby fails" {
  update_test_edit_keys "$dir" 'del(.standby)'
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"has no standby ml_dsa_87 key"* ]]
}

@test "an ECDSA P-384 key in an ml_dsa_87 slot fails" {
  set_field .standby.ml_dsa_87 "$(ml_dsa_test_der64 "$dir/b.p384.pub.pem")"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"is not an ML-DSA-87 key"* ]]
}

@test "a P-256 key in an ecdsa_p384 slot fails" {
  ecdsa_test_key "$dir" p256 P-256
  set_field .current.ecdsa_p384 "$(ml_dsa_test_der64 "$dir/p256.pub.pem")"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"is not an ECDSA P-384 key"* ]]
}

@test "a key shared by both pairs fails" {
  set_field .standby.ecdsa_p384 "$(ml_dsa_test_der64 "$dir/a.p384.pub.pem")"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"holds one key in both pairs"* ]]

  update_test_keys "$dir" a b
  update_test_edit_keys "$dir" '.standby = .current'
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"holds one key in both pairs"* ]]
}

@test "an endpoint naming another id fails" {
  set_field .current.endpoint "https://updates.kubetail.com/desktop/stable/latest-$(cat "$dir/b.id").json"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"current endpoint is not"* ]]

  set_field .current.endpoint "https://example.com/latest-$(cat "$dir/a.id").json"
  check
  [ "$status" -eq 1 ]
}

@test "unknown fields fail" {
  set_field .previous x
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"unknown fields: previous"* ]]

  update_test_keys "$dir" a b
  set_field .current.ed25519 x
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
