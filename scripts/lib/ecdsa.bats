#!/usr/bin/env bats

setup() {
  # shellcheck source=scripts/lib/ml-dsa-testing.bash
  . "$(dirname "$BATS_TEST_FILENAME")/ml-dsa-testing.bash"
  # The release scripts that use this library need OpenSSL 3.5 for ML-DSA.
  ml_dsa_skip_unless_supported
  # shellcheck source=scripts/lib/ecdsa.sh
  . "$(dirname "$BATS_TEST_FILENAME")/ecdsa.sh"
  dir=$BATS_TEST_TMPDIR
  ecdsa_test_key "$dir" key
  echo "a file to sign" >"$dir/file"
}

@test "ecdsa_require_p384 passes a P-384 key" {
  run ecdsa_require_p384 "$dir/key.pub.pem"
  [ "$status" -eq 0 ]
}

@test "ecdsa_require_p384 refuses a key on another curve or of another algorithm" {
  ecdsa_test_key "$dir" p256 P-256
  ecdsa_test_key "$dir" p521 P-521
  openssl genpkey -algorithm ED25519 -out "$dir/ed.pem"
  openssl pkey -in "$dir/ed.pem" -pubout -out "$dir/ed.pub.pem"
  for key in p256 p521 ed; do
    run ecdsa_require_p384 "$dir/$key.pub.pem"
    [ "$status" -eq 1 ]
    [[ "$output" == *"not an ECDSA P-384 key"* ]]
  done
}

@test "ecdsa_require_p384 refuses a point that is not uncompressed" {
  for form in hybrid compressed; do
    openssl ec -pubin -in "$dir/key.pub.pem" -conv_form "$form" -out "$dir/$form.pub.pem" 2>/dev/null
    run ecdsa_require_p384 "$dir/$form.pub.pem"
    [ "$status" -eq 1 ]
    [[ "$output" == *"is not an ECDSA P-384 key"* ]]
  done
}

@test "ecdsa_sign writes a SHA-384 signature the public key verifies" {
  run ecdsa_sign "$dir/key.pem" "$dir/file" "$dir/key.pub.pem"
  [ "$status" -eq 0 ]
  openssl dgst -sha384 -verify "$dir/key.pub.pem" -signature "$dir/file.p384.sig" "$dir/file"
  run ecdsa_verify "$dir/key.pub.pem" "$dir/file" "$dir/file.p384.sig"
  [ "$status" -eq 0 ]
}

@test "ecdsa_verify refuses a signature over other bytes" {
  ecdsa_sign "$dir/key.pem" "$dir/file" "$dir/key.pub.pem"
  echo changed >"$dir/file"
  run ecdsa_verify "$dir/key.pub.pem" "$dir/file" "$dir/file.p384.sig"
  [ "$status" -ne 0 ]
}

@test "ecdsa_sign refuses a private key that is not the pinned one" {
  ecdsa_test_key "$dir" other
  run ecdsa_sign "$dir/other.pem" "$dir/file" "$dir/key.pub.pem"
  [ "$status" -eq 1 ]
  [[ "$output" == *"not the one"* ]]
  [ ! -e "$dir/file.p384.sig" ]
}

@test "ecdsa_sign refuses a pinned key on another curve" {
  ecdsa_test_key "$dir" p256 P-256
  run ecdsa_sign "$dir/p256.pem" "$dir/file" "$dir/p256.pub.pem"
  [ "$status" -eq 1 ]
  [ ! -e "$dir/file.p384.sig" ]
}

@test "ecdsa_sign refuses an encrypted key without prompting" {
  openssl pkey -in "$dir/key.pem" -aes-256-cbc -passout pass:secret -out "$dir/encrypted.pem"
  run ecdsa_sign "$dir/encrypted.pem" "$dir/file" "$dir/key.pub.pem" </dev/null
  [ "$status" -eq 1 ]
  [ ! -e "$dir/file.p384.sig" ]
}
