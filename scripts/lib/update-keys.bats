#!/usr/bin/env bats

setup() {
  # shellcheck source=scripts/lib/ml-dsa-testing.bash
  . "$(dirname "$BATS_TEST_FILENAME")/ml-dsa-testing.bash"
  ml_dsa_skip_unless_supported
  lib="$(dirname "$BATS_TEST_FILENAME")"
  # shellcheck source=scripts/lib/ml-dsa.sh
  . "$lib/ml-dsa.sh"
  # shellcheck source=scripts/lib/ecdsa.sh
  . "$lib/ecdsa.sh"
  # shellcheck source=scripts/lib/release-keys.sh
  . "$lib/release-keys.sh"
  # shellcheck source=scripts/lib/update-keys.sh
  . "$lib/update-keys.sh"
  dir=$BATS_TEST_TMPDIR
  update_test_pair "$dir" a
  update_test_pair "$dir" b
  update_test_keys "$dir" a b
}

@test "update_keys_pair writes a slot's keys and prints its id" {
  run update_keys_pair "$dir/update-keys.json" standby "$dir"
  [ "$status" -eq 0 ]
  [ "$output" = "$(cat "$dir/b.id")" ]
  cmp "$dir/standby.ml_dsa_87.pem" "$dir/b.pub.pem"
  cmp "$dir/standby.ecdsa_p384.pem" "$dir/b.p384.pub.pem"
}

@test "update_keys_private_pair prints the id of the pair the private keys make" {
  run update_keys_private_pair "$dir/a.pem" "$dir/a.p384.pem" "$dir" x
  [ "$status" -eq 0 ]
  [ "$output" = "$(cat "$dir/a.id")" ]
  cmp "$dir/x.ml_dsa_87.pem" "$dir/a.pub.pem"
}

@test "update_keys_private_pair refuses each key in the other's slot, and a P-256 key" {
  run update_keys_private_pair "$dir/a.p384.pem" "$dir/a.p384.pem" "$dir" x
  [ "$status" -eq 1 ]
  [[ "$output" == *"ML-DSA-87 secret is not an ML-DSA-87 key"* ]]
  run update_keys_private_pair "$dir/a.pem" "$dir/a.pem" "$dir" x
  [ "$status" -eq 1 ]
  [[ "$output" == *"ECDSA P-384 secret is not an ECDSA P-384 key"* ]]
  ecdsa_test_key "$dir" p256 P-256
  run update_keys_private_pair "$dir/a.pem" "$dir/p256.pem" "$dir" x
  [ "$status" -eq 1 ]
  run update_keys_private_pair "$dir/a.pem" "$dir/missing.pem" "$dir" x
  [ "$status" -eq 1 ]
  [[ "$output" == *"cannot read the x pair's private keys"* ]]
}

@test "update_keys_share tells pairs that share a key from pairs that do not" {
  update_keys_pair "$dir/update-keys.json" current "$dir" >/dev/null
  update_keys_pair "$dir/update-keys.json" standby "$dir" >/dev/null
  ! update_keys_share "$dir/current" "$dir/standby"
  cp "$dir/current.ecdsa_p384.pem" "$dir/standby.ecdsa_p384.pem"
  update_keys_share "$dir/current" "$dir/standby"
}

@test "update_keys_throwaway_pair makes a pair of the slot's algorithms" {
  update_keys_throwaway_pair "$dir" t >"$dir/t.json"
  jq --argjson t "$(cat "$dir/t.json")" '.current = ($t + {endpoint: .current.endpoint})' \
    "$dir/update-keys.json" >"$dir/keys.json"
  run update_keys_pair "$dir/keys.json" current "$dir"
  [ "$status" -eq 0 ]
  run update_keys_private_pair "$dir/t.ml_dsa_87.key" "$dir/t.ecdsa_p384.key" "$dir" t
  [ "$status" -eq 0 ]
}
