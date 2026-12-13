#!/usr/bin/env bats

setup() {
  # shellcheck source=scripts/lib/ml-dsa-testing.bash
  . "$(dirname "$BATS_TEST_FILENAME")/lib/ml-dsa-testing.bash"
  ml_dsa_skip_unless_supported
  dir=$BATS_TEST_TMPDIR
  script="$(dirname "$BATS_TEST_FILENAME")/sign-release.sh"
  release_test_keys "$dir" previous
  export KUBETAIL_RELEASE_KEYS="$dir/release-keys.json"
  echo "a file to sign" >"$dir/file"
}

sign() {
  run bash "$script" "$dir/file"
}

@test "sign_release_signs_what_the_public_keys_verify" {
  sign
  [ "$status" -eq 0 ]
  openssl pkeyutl -verify -rawin -pubin -inkey "$dir/current.pub.pem" -in "$dir/file" -sigfile "$dir/file.sig"
  openssl pkeyutl -verify -rawin -digest sha384 -pubin -inkey "$dir/current.p384.pub.pem" -in "$dir/file" \
    -sigfile "$dir/file.p384.sig"
}

@test "sign_release_refuses_a_key_that_is_not_the_committed_one" {
  ml_dsa_test_key "$dir" other
  ecdsa_test_key "$dir" other.p384
  RELEASE_MLDSA87_SIGNING_KEY=$(cat "$dir/other.pem") sign
  [ "$status" -eq 1 ]
  [ ! -e "$dir/file.sig" ]
  RELEASE_ECDSAP384_SIGNING_KEY=$(cat "$dir/other.p384.pem") sign
  [ "$status" -eq 1 ]
  [ ! -e "$dir/file.p384.sig" ]
}

@test "sign_release_refuses_the_previous_keys" {
  RELEASE_MLDSA87_SIGNING_KEY=$(cat "$dir/previous.pem") sign
  [ "$status" -eq 1 ]
  [ ! -e "$dir/file.sig" ]
  RELEASE_ECDSAP384_SIGNING_KEY=$(cat "$dir/previous.p384.pem") sign
  [ "$status" -eq 1 ]
  [ ! -e "$dir/file.p384.sig" ]
}

@test "a missing key fails without prompting" {
  for var in RELEASE_MLDSA87_SIGNING_KEY RELEASE_ECDSAP384_SIGNING_KEY; do
    env "$var=" bash "$script" "$dir/file" </dev/null 2>"$dir/err" && false
    grep -q "$var is not set" "$dir/err"
    [ ! -e "$dir/file.sig" ]
  done
}

@test "an encrypted key fails without prompting" {
  openssl pkey -in "$dir/current.pem" -aes-256-cbc -passout pass:secret -out "$dir/encrypted.pem"
  openssl pkey -in "$dir/current.p384.pem" -aes-256-cbc -passout pass:secret -out "$dir/encrypted.p384.pem"
  RELEASE_MLDSA87_SIGNING_KEY=$(cat "$dir/encrypted.pem") run bash "$script" "$dir/file" </dev/null
  [ "$status" -eq 1 ]
  [ ! -e "$dir/file.sig" ]
  RELEASE_ECDSAP384_SIGNING_KEY=$(cat "$dir/encrypted.p384.pem") run bash "$script" "$dir/file" </dev/null
  [ "$status" -eq 1 ]
  [ ! -e "$dir/file.p384.sig" ]
}

@test "placeholder release keys fail before signing" {
  printf '{"current": {"ml_dsa_87": "", "ecdsa_p384": ""}}\n' >"$dir/release-keys.json"
  sign
  [ "$status" -eq 1 ]
  [ ! -e "$dir/file.sig" ]
  [ ! -e "$dir/file.p384.sig" ]
}
