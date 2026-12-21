#!/usr/bin/env bats

setup() {
  # shellcheck source=scripts/lib/ml-dsa-testing.bash
  . "$(dirname "$BATS_TEST_FILENAME")/ml-dsa-testing.bash"
  ml_dsa_skip_unless_supported
  lib=$(dirname "$BATS_TEST_FILENAME")
  # shellcheck source=scripts/lib/ml-dsa.sh
  . "$lib/ml-dsa.sh"
  # shellcheck source=scripts/lib/ecdsa.sh
  . "$lib/ecdsa.sh"
  # shellcheck source=scripts/lib/release-keys.sh
  . "$lib/release-keys.sh"
  dir=$BATS_TEST_TMPDIR
  release_test_keys "$dir"
  keys="$dir/release-keys.json"
}

@test "release_key writes each algorithm's key of a slot" {
  run release_key "$keys" current ml_dsa_87 "$dir/out.pem"
  [ "$status" -eq 0 ]
  [ "$(ml_dsa_der_hex "$dir/out.pem")" = "$(ml_dsa_der_hex "$dir/current.pub.pem")" ]
  run release_key "$keys" current ecdsa_p384 "$dir/out.pem"
  [ "$status" -eq 0 ]
  [ "$(ml_dsa_der_hex "$dir/out.pem")" = "$(ml_dsa_der_hex "$dir/current.p384.pub.pem")" ]
}

@test "release_key refuses an empty or absent key or slot" {
  release_test_edit_keys "$dir" '.current.ecdsa_p384 = ""'
  run release_key "$keys" current ecdsa_p384 "$dir/out.pem"
  [ "$status" -eq 1 ]
  [[ "$output" == *"has no current ecdsa_p384 key"* ]]
  run release_key "$keys" previous ml_dsa_87 "$dir/out.pem"
  [ "$status" -eq 1 ]
  [[ "$output" == *"has no previous ml_dsa_87 key"* ]]
}

@test "release_key refuses a key that is not base64 of a key" {
  release_test_edit_keys "$dir" '.current.ml_dsa_87 = "bm90IGEga2V5"'
  run release_key "$keys" current ml_dsa_87 "$dir/out.pem"
  [ "$status" -eq 1 ]
  [[ "$output" == *"is not a public key"* ]]
}

@test "release_key refuses a key with bytes after its DER" {
  for alg in ml_dsa_87 ecdsa_p384; do
    pub="$dir/current.pub.pem"
    [ "$alg" = ecdsa_p384 ] && pub="$dir/current.p384.pub.pem"
    release_test_edit_keys "$dir" --arg alg "$alg" \
      --arg v "$( (openssl pkey -pubin -in "$pub" -outform DER; printf 'junk') | openssl base64 -A)" '.current[$alg] = $v'
    run release_key "$keys" current "$alg" "$dir/out.pem"
    [ "$status" -eq 1 ]
    [[ "$output" == *"not exactly one key's DER"* ]]
  done
}

@test "release_key refuses a key of another algorithm than its field's" {
  release_test_edit_keys "$dir" '.current |= {ml_dsa_87: .ecdsa_p384, ecdsa_p384: .ml_dsa_87}'
  run release_key "$keys" current ml_dsa_87 "$dir/out.pem"
  [ "$status" -eq 1 ]
  [[ "$output" == *"is not an ML-DSA-87 key"* ]]
  run release_key "$keys" current ecdsa_p384 "$dir/out.pem"
  [ "$status" -eq 1 ]
  [[ "$output" == *"is not an ECDSA P-384 key"* ]]
}


@test "release_key decodes a key openssl would cut short from a pipe" {
  # An openssl that decodes only the first 1,024 characters of base64 piped to
  # it, as a native Windows openssl can when Git Bash writes a key in parts.
  mkdir "$dir/bin"
  cat >"$dir/bin/openssl" <<'SH'
#!/bin/sh
case "$*" in
"base64 -d -A") head -c 1024 | "$OPENSSL" "$@" ;;
*) exec "$OPENSSL" "$@" ;;
esac
SH
  chmod +x "$dir/bin/openssl"
  OPENSSL=$(command -v openssl) PATH="$dir/bin:$PATH" run release_key "$keys" current ml_dsa_87 "$dir/out.pem"
  [ "$status" -eq 0 ] || { echo "$output"; return 1; }
  [ "$(ml_dsa_der_hex "$dir/out.pem")" = "$(ml_dsa_der_hex "$dir/current.pub.pem")" ]
  [ ! -e "$dir/out.pem.b64" ] && [ ! -e "$dir/out.pem.der" ]
}
