#!/usr/bin/env bats

setup() {
  # shellcheck source=scripts/lib/ml-dsa-testing.bash
  . "$(dirname "$BATS_TEST_FILENAME")/lib/ml-dsa-testing.bash"
  ml_dsa_skip_unless_supported
  dir=$BATS_TEST_TMPDIR
  script="$(dirname "$BATS_TEST_FILENAME")/check-release-keys.sh"
}

check() {
  run bash "$script" "$dir/release-keys.json"
}

# set_field <jq path> <value>: changes one field of release-keys.json.
set_field() {
  release_test_edit_keys "$dir" --arg v "$2" "$1 = \$v"
}

@test "a file with a current pair passes" {
  release_test_keys "$dir"
  check
  [ "$status" -eq 0 ]
}

@test "a file with a previous key passes" {
  release_test_keys "$dir" previous
  check
  [ "$status" -eq 0 ]
}

@test "check_release_keys_refuses_placeholders" {
  printf '{"current": {"ml_dsa_87": "", "ecdsa_p384": ""}}\n' >"$dir/release-keys.json"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"has no current ml_dsa_87 key"* ]]
}

@test "the committed release-keys.json passes once it holds keys" {
  keys="$(dirname "$BATS_TEST_FILENAME")/../release-keys.json"
  [ -n "$(jq -r '.current.ml_dsa_87' "$keys")" ] || skip "release-keys.json holds placeholders until task 1"
  run bash "$script" "$keys"
  [ "$status" -eq 0 ]
}

@test "a gpg fingerprint passes, and a placeholder or malformed one fails" {
  release_test_keys "$dir"
  set_field .gpg 0123456789ABCDEF0123456789ABCDEF01234567
  check
  [ "$status" -eq 0 ]
  for bad in '' 0123456789abcdef0123456789abcdef01234567 0123; do
    set_field .gpg "$bad"
    check
    [ "$status" -eq 1 ]
    [[ "$output" == *"gpg is not a fingerprint"* ]]
  done
}

@test "a key of an unknown algorithm fails" {
  release_test_keys "$dir"
  set_field .current.slh_dsa x
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"unknown algorithms: slh_dsa"* ]]
}

@test "check_release_keys_refuses_half_a_pair" {
  for alg in ml_dsa_87 ecdsa_p384; do
    release_test_keys "$dir"
    release_test_edit_keys "$dir" --arg alg "$alg" 'del(.current[$alg])'
    check
    [ "$status" -eq 1 ]
    [[ "$output" == *"has no current $alg key"* ]]
  done
}

@test "a standby slot fails as an unknown field" {
  release_test_keys "$dir"
  release_test_edit_keys "$dir" '.standby = .current'
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"unknown fields: standby"* ]]
}

@test "check_release_keys_refuses_a_key_in_the_wrong_slot" {
  ml_dsa_test_key "$dir" k65 ML-DSA-65
  ecdsa_test_key "$dir" p256 P-256
  release_test_keys "$dir"
  for bad in "ml_dsa_87 k65 not an ML-DSA-87 key" "ml_dsa_87 current.p384 not an ML-DSA-87 key" \
    "ecdsa_p384 p256 not an ECDSA P-384 key" "ecdsa_p384 current not an ECDSA P-384 key"; do
    read -r alg key message <<<"$bad"
    cp "$dir/release-keys.json" "$dir/good.json"
    set_field ".current.$alg" "$(ml_dsa_test_der64 "$dir/$key.pub.pem")"
    check
    [ "$status" -eq 1 ]
    [[ "$output" == *"$message"* ]]
    cp "$dir/good.json" "$dir/release-keys.json"
  done
}

@test "a key in two slots fails" {
  release_test_keys "$dir" previous
  for alg in ml_dsa_87 ecdsa_p384; do
    cp "$dir/release-keys.json" "$dir/good.json"
    release_test_edit_keys "$dir" --arg alg "$alg" '.previous[$alg] = .current[$alg]'
    check
    [ "$status" -eq 1 ]
    [[ "$output" == *"one $alg key as both current and previous"* ]]
    cp "$dir/good.json" "$dir/release-keys.json"
  done
}

@test "an unknown field fails" {
  release_test_keys "$dir"
  set_field .previos.ml_dsa_87 "$(ml_dsa_test_der64 "$dir/current.pub.pem")"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"unknown fields: previos"* ]]
}

@test "a file that is not a JSON object fails" {
  echo '[]' >"$dir/release-keys.json"
  check
  [ "$status" -eq 1 ]
}
