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

@test "update_keys_key_id names either key by the SHA-256 of its DER" {
  for key in b.pub.pem b.p384.pub.pem; do
    run update_keys_key_id "$dir/$key"
    [ "$status" -eq 0 ]
    [ "$output" = "$(openssl pkey -pubin -in "$dir/$key" -outform DER | openssl dgst -sha256 -r | cut -c1-64)" ]
  done
}

@test "update_keys_key_id of a fixed key is the value computed by hand" {
  # The SPKI of an all-zero ML-DSA-87 public key, hashed with sha256sum.
  {
    printf '\x30\x82\x0a\x32\x30\x0b\x06\x09\x60\x86\x48\x01\x65\x03\x04\x03\x13\x03\x82\x0a\x21\x00'
    head -c 2592 /dev/zero
  } >"$dir/zero.der"
  openssl pkey -pubin -inform DER -in "$dir/zero.der" -out "$dir/zero.pem"
  run update_keys_key_id "$dir/zero.pem"
  [ "$status" -eq 0 ]
  [ "$output" = ff1ed4d6678dcd17127ac2e6c58786f56a9616e24df415b5b65f4fe227f9c0bc ]
}

@test "update_keys_key_id of an unreadable key fails" {
  run update_keys_key_id "$dir/missing.pem"
  [ "$status" -eq 1 ]
  [[ "$output" == *"is not a public key"* ]]
}

@test "update_keys_count counts the pairs, and fails with no list" {
  run update_keys_count "$dir/update-keys.json"
  [ "$status" -eq 0 ]
  [ "$output" = 2 ]
  echo '{"pairs": {}}' >"$dir/keys.json"
  run update_keys_count "$dir/keys.json"
  [ "$status" -eq 1 ]
  [[ "$output" == *"has no list of pairs"* ]]
}

@test "update_keys_pair writes the nth pair's keys" {
  run update_keys_pair "$dir/update-keys.json" 2 "$dir"
  [ "$status" -eq 0 ]
  cmp "$dir/pair-2.ml_dsa_87.pem" "$dir/b.pub.pem"
  cmp "$dir/pair-2.ecdsa_p384.pem" "$dir/b.p384.pub.pem"
}

@test "update_keys_pair refuses a pair past the list's end, and a placeholder" {
  run update_keys_pair "$dir/update-keys.json" 3 "$dir"
  [ "$status" -eq 1 ]
  [[ "$output" == *"has no ml_dsa_87 key in pair 3"* ]]
  update_test_edit_keys "$dir" '.pairs[0].ecdsa_p384 = ""'
  run update_keys_pair "$dir/update-keys.json" 1 "$dir"
  [ "$status" -eq 1 ]
  [[ "$output" == *"has no ecdsa_p384 key in pair 1"* ]]
}

@test "update_keys_private_pair writes the public halves of the private keys" {
  run update_keys_private_pair "$dir/a.pem" "$dir/a.p384.pem" "$dir" x
  [ "$status" -eq 0 ]
  cmp "$dir/x.ml_dsa_87.pem" "$dir/a.pub.pem"
}

@test "update_keys_private_pair refuses each key in the other's slot, and a P-256 key" {
  run update_keys_private_pair "$dir/a.p384.pem" "$dir/a.p384.pem" "$dir" x
  [ "$status" -eq 1 ]
  [[ "$output" == *"x's ML-DSA-87 secret is not an ML-DSA-87 key"* ]]
  run update_keys_private_pair "$dir/a.pem" "$dir/a.pem" "$dir" x
  [ "$status" -eq 1 ]
  [[ "$output" == *"x's ECDSA P-384 secret is not an ECDSA P-384 key"* ]]
  ecdsa_test_key "$dir" p256 P-256
  run update_keys_private_pair "$dir/a.pem" "$dir/p256.pem" "$dir" x
  [ "$status" -eq 1 ]
  run update_keys_private_pair "$dir/a.pem" "$dir/missing.pem" "$dir" x
  [ "$status" -eq 1 ]
  [[ "$output" == *"cannot read x's private keys"* ]]
}

@test "update_keys_share and update_keys_same tell pairs apart" {
  update_keys_pair "$dir/update-keys.json" 1 "$dir" >/dev/null
  update_keys_pair "$dir/update-keys.json" 2 "$dir" >/dev/null
  run update_keys_share "$dir/pair-1" "$dir/pair-2"
  [ "$status" -ne 0 ]
  run update_keys_same "$dir/pair-1" "$dir/pair-2"
  [ "$status" -ne 0 ]
  update_keys_same "$dir/pair-1" "$dir/pair-1"
  cp "$dir/pair-1.ecdsa_p384.pem" "$dir/pair-2.ecdsa_p384.pem"
  update_keys_share "$dir/pair-1" "$dir/pair-2"
  run update_keys_same "$dir/pair-1" "$dir/pair-2"
  [ "$status" -ne 0 ]
}

@test "update_keys_throwaway_pair makes a pair of the list's algorithms" {
  update_keys_throwaway_pair "$dir" t >"$dir/t.json"
  jq --argjson t "$(cat "$dir/t.json")" '.pairs[0] = $t' \
    "$dir/update-keys.json" >"$dir/keys.json"
  run update_keys_pair "$dir/keys.json" 1 "$dir"
  [ "$status" -eq 0 ]
  run update_keys_private_pair "$dir/t.ml_dsa_87.key" "$dir/t.ecdsa_p384.key" "$dir" t
  [ "$status" -eq 0 ]
}
