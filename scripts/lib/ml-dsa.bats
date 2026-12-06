#!/usr/bin/env bats

setup() {
  # shellcheck source=scripts/lib/ml-dsa-testing.bash
  . "$(dirname "$BATS_TEST_FILENAME")/ml-dsa-testing.bash"
  ml_dsa_skip_unless_supported
  # shellcheck source=scripts/lib/ml-dsa.sh
  . "$(dirname "$BATS_TEST_FILENAME")/ml-dsa.sh"
  dir=$BATS_TEST_TMPDIR
  ml_dsa_test_key "$dir" key
  echo "a file to sign" >"$dir/file"
}

# fake_openssl <version line>: for the rest of the test, openssl is a program
# that prints the line.
fake_openssl() {
  mkdir -p "$dir/bin"
  printf '#!/bin/sh\necho "%s"\n' "$1" >"$dir/bin/openssl"
  chmod +x "$dir/bin/openssl"
  PATH="$dir/bin:$PATH"
}

@test "ml_dsa_key_id_is_the_sha512_prefix_of_the_der" {
  want=$(openssl pkey -pubin -in "$dir/key.pub.pem" -outform DER | openssl dgst -sha512 -r | cut -c1-16 | tr a-f A-F)
  run ml_dsa_key_id "$dir/key.pub.pem"
  [ "$status" -eq 0 ]
  [ "${#output}" -eq 16 ]
  [ "$output" = "$want" ]
}

@test "ml_dsa_key_id of a fixed key is the value computed by hand" {
  # The SPKI of an all-zero ML-DSA-87 public key. Its id, the first 8 bytes of
  # the SHA-512 of these 2,614 bytes, was computed with sha512sum.
  {
    printf '\x30\x82\x0a\x32\x30\x0b\x06\x09\x60\x86\x48\x01\x65\x03\x04\x03\x13\x03\x82\x0a\x21\x00'
    head -c 2592 /dev/zero
  } >"$dir/zero.der"
  openssl pkey -pubin -inform DER -in "$dir/zero.der" -out "$dir/zero.pem"
  run ml_dsa_key_id "$dir/zero.pem"
  [ "$status" -eq 0 ]
  [ "$output" = 57868FECB947AC2C ]
}

@test "ml_dsa_key_id of an unreadable key fails under plain sh" {
  run sh -c '. "$1" && ml_dsa_key_id "$2"' sh "$(dirname "$BATS_TEST_FILENAME")/ml-dsa.sh" "$dir/missing.pem"
  [ "$status" -eq 1 ]
  [[ "$output" == *"is not a public key"* ]]
}

@test "ml_dsa_fingerprint is the whole sha512 of the der" {
  run ml_dsa_fingerprint "$dir/key.pub.pem"
  [ "$status" -eq 0 ]
  [ "${#output}" -eq 128 ]
  [[ "$output" =~ ^[0-9a-f]+$ ]]
}

@test "ml_dsa_require_openssl_refuses_openssl_without_ml_dsa" {
  fake_openssl "OpenSSL 3.0.13 30 Jan 2024"
  run ml_dsa_require_openssl
  [ "$status" -eq 1 ]
  [[ "$output" == *"OpenSSL 3.5 or later"* ]]
}

@test "ml_dsa_require_openssl refuses LibreSSL" {
  fake_openssl "LibreSSL 3.3.6"
  run ml_dsa_require_openssl
  [ "$status" -eq 1 ]
}

@test "ml_dsa_require_openssl accepts 3.5 and later" {
  for v in 3.5.0 3.6.1 3.10.0 4.0.0; do
    fake_openssl "OpenSSL $v 1 Jan 2026"
    run ml_dsa_require_openssl
    [ "$status" -eq 0 ]
  done
}

@test "ml_dsa_require_ml_dsa_87 refuses ML-DSA-65 and Ed25519 keys" {
  ml_dsa_test_key "$dir" k65 ML-DSA-65
  ml_dsa_test_key "$dir" ed ED25519
  run ml_dsa_require_ml_dsa_87 "$dir/k65.pub.pem"
  [ "$status" -eq 1 ]
  run ml_dsa_require_ml_dsa_87 "$dir/ed.pub.pem"
  [ "$status" -eq 1 ]
  run ml_dsa_require_ml_dsa_87 "$dir/key.pub.pem"
  [ "$status" -eq 0 ]
}

@test "ml_dsa_sign signs what the public key verifies" {
  run ml_dsa_sign "$dir/key.pem" "$dir/file" "$dir/key.pub.pem"
  [ "$status" -eq 0 ]
  openssl pkeyutl -verify -rawin -pubin -inkey "$dir/key.pub.pem" -in "$dir/file" -sigfile "$dir/file.sig"
}

@test "ml_dsa_verify refuses a signature over another file or by another key" {
  ml_dsa_test_key "$dir" other
  openssl pkeyutl -sign -rawin -inkey "$dir/key.pem" -in "$dir/file" -out "$dir/file.sig"
  echo "another file" >"$dir/other"
  run ml_dsa_verify "$dir/key.pub.pem" "$dir/file" "$dir/file.sig"
  [ "$status" -eq 0 ]
  run ml_dsa_verify "$dir/key.pub.pem" "$dir/other" "$dir/file.sig"
  [ "$status" -ne 0 ]
  run ml_dsa_verify "$dir/other.pub.pem" "$dir/file" "$dir/file.sig"
  [ "$status" -ne 0 ]
}

@test "ml_dsa_sign_refuses_a_matching_pair_that_is_not_ml_dsa_87" {
  ml_dsa_test_key "$dir" k65 ML-DSA-65
  run ml_dsa_sign "$dir/k65.pem" "$dir/file" "$dir/k65.pub.pem"
  [ "$status" -eq 1 ]
  [ ! -e "$dir/file.sig" ]
}

@test "ml_dsa_sign refuses a private key that is not the public key's" {
  ml_dsa_test_key "$dir" other
  run ml_dsa_sign "$dir/other.pem" "$dir/file" "$dir/key.pub.pem"
  [ "$status" -eq 1 ]
  [ ! -e "$dir/file.sig" ]
}

@test "ml_dsa_sign refuses an encrypted key without prompting" {
  openssl pkey -in "$dir/key.pem" -aes-256-cbc -passout pass:secret -out "$dir/encrypted.pem"
  run ml_dsa_sign "$dir/encrypted.pem" "$dir/file" "$dir/key.pub.pem" </dev/null
  [ "$status" -eq 1 ]
  [ ! -e "$dir/file.sig" ]
}
