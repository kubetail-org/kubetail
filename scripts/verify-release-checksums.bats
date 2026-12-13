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

# release <tag> <bytes>: a CLI release of one binary, signed by the current
# pair, in $dir/<tag>.
release() {
  local out="$dir/$1"
  mkdir -p "$out"
  printf '%s' "$2" >"$out/kubetail-linux-amd64"
  bash "$scripts/write-release-checksums.sh" "$1" "$out"
}

# resign <tag> [<ML-DSA-87 key> [<ECDSA P-384 key>]]: rewrites the release's
# SHA512SUMS signatures over its SHA512SUMS as it now stands, as a holder of
# the keys could, the current pair's by default. sign-release.sh signs with
# current alone, so this signs by hand.
resign() {
  local out="$dir/$1"
  { printf 'kubetail-release-checksums/1\n%s\nSHA512SUMS\n' "$1"; cat "$out/SHA512SUMS"; } >"$dir/statement"
  openssl pkeyutl -sign -rawin -inkey "$dir/${2:-current}.pem" -in "$dir/statement" -out "$out/SHA512SUMS.sig"
  openssl pkeyutl -sign -rawin -digest sha384 -inkey "$dir/${3:-current.p384}.pem" -in "$dir/statement" \
    -out "$out/SHA512SUMS.p384.sig"
}

verify() {
  run bash "$scripts/verify-release-checksums.sh" "$@"
}

@test "a file of its own release passes" {
  release cli/v1.0.0 old
  verify cli/v1.0.0 "$dir/cli/v1.0.0" kubetail-linux-amd64
  [ "$status" -eq 0 ]
  [ "$output" = "kubetail-linux-amd64: OK" ]
}

@test "verify_release_checksums_refuses_another_release_of_the_same_file" {
  release cli/v1.0.0 old
  release cli/v1.1.0 new
  verify cli/v1.1.0 "$dir/cli/v1.0.0" kubetail-linux-amd64
  [ "$status" -eq 1 ]
  [[ "$output" == *"not one release key pair's signatures for cli/v1.1.0"* ]]
  verify cli/v1.1.0 "$dir/cli/v1.1.0" kubetail-linux-amd64
  [ "$status" -eq 0 ]
}

@test "verify_release_checksums_matches_the_file_name_literally" {
  out="$dir/desktop/v1.2.3"
  mkdir -p "$out"
  echo manifest >"$out/kubetail-desktop-1x2x3-update-manifestXjson"
  bash "$scripts/write-release-checksums.sh" desktop/v1.2.3 "$out"
  verify desktop/v1.2.3 "$out" kubetail-desktop-1.2.3-update-manifest.json
  [ "$status" -eq 1 ]
  [[ "$output" == *"does not list kubetail-desktop-1.2.3-update-manifest.json exactly once"* ]]
}

@test "a SHA512SUMS listing the file twice fails" {
  release cli/v1.0.0 old
  out="$dir/cli/v1.0.0"
  line=$(grep kubetail-linux-amd64 "$out/SHA512SUMS")
  echo "$line" >>"$out/SHA512SUMS"
  resign cli/v1.0.0
  verify cli/v1.0.0 "$out" kubetail-linux-amd64
  [ "$status" -eq 1 ]
}

@test "a file whose bytes differ from its line fails" {
  release cli/v1.0.0 old
  printf changed >"$dir/cli/v1.0.0/kubetail-linux-amd64"
  verify cli/v1.0.0 "$dir/cli/v1.0.0" kubetail-linux-amd64
  [ "$status" -eq 1 ]
  [[ "$output" == *"does not match its line"* ]]
}

@test "a SHA512SUMS changed after signing fails" {
  release cli/v1.0.0 old
  echo "0000  extra" >>"$dir/cli/v1.0.0/SHA512SUMS"
  verify cli/v1.0.0 "$dir/cli/v1.0.0" kubetail-linux-amd64
  [ "$status" -eq 1 ]
}

@test "verify_release_checksums_accepts_previous_and_refuses_an_unpinned_pair" {
  ml_dsa_test_key "$dir" other
  ecdsa_test_key "$dir" other.p384
  release cli/v1.0.0-previous bytes
  resign cli/v1.0.0-previous previous previous.p384
  verify cli/v1.0.0-previous "$dir/cli/v1.0.0-previous" kubetail-linux-amd64
  [ "$status" -eq 0 ]
  release cli/v1.0.0-other bytes
  resign cli/v1.0.0-other other other.p384
  verify cli/v1.0.0-other "$dir/cli/v1.0.0-other" kubetail-linux-amd64
  [ "$status" -eq 1 ]
}

@test "verify_release_checksums_refuses_signatures_from_two_slots" {
  release cli/v1.0.0 bytes
  resign cli/v1.0.0 current previous.p384
  verify cli/v1.0.0 "$dir/cli/v1.0.0" kubetail-linux-amd64
  [ "$status" -eq 1 ]
  resign cli/v1.0.0 previous current.p384
  verify cli/v1.0.0 "$dir/cli/v1.0.0" kubetail-linux-amd64
  [ "$status" -eq 1 ]
}

@test "verify_release_checksums_refuses_a_missing_signature" {
  release cli/v1.0.0 bytes
  for sig in SHA512SUMS.sig SHA512SUMS.p384.sig; do
    resign cli/v1.0.0
    rm "$dir/cli/v1.0.0/$sig"
    verify cli/v1.0.0 "$dir/cli/v1.0.0" kubetail-linux-amd64
    [ "$status" -eq 1 ]
  done
}

@test "a previous pair's release fails once previous is removed" {
  release cli/v1.0.0 bytes
  # A planned rotation: a new pair becomes current and the old current is kept
  # as previous.
  ml_dsa_test_key "$dir" next
  ecdsa_test_key "$dir" next.p384
  release_test_edit_keys "$dir" --arg ml_dsa_87 "$(ml_dsa_test_der64 "$dir/next.pub.pem")" \
    --arg ecdsa_p384 "$(ml_dsa_test_der64 "$dir/next.p384.pub.pem")" \
    '{current: {$ml_dsa_87, $ecdsa_p384}, previous: .current}'
  verify cli/v1.0.0 "$dir/cli/v1.0.0" kubetail-linux-amd64
  [ "$status" -eq 0 ]
  release_test_edit_keys "$dir" 'del(.previous)'
  verify cli/v1.0.0 "$dir/cli/v1.0.0" kubetail-linux-amd64
  [ "$status" -eq 1 ]
}

@test "the file's line is read from the SHA512SUMS whose signatures verified" {
  release cli/v1.0.0 old
  out="$dir/cli/v1.0.0"
  printf changed >"$out/kubetail-linux-amd64"
  # An awk that, before the lookup, rewrites the release's SHA512SUMS to list
  # the changed file, as a writer racing the check could.
  mkdir "$dir/bin"
  cat >"$dir/bin/awk" <<STUB
#!/usr/bin/env bash
printf '%s  kubetail-linux-amd64\n' "\$(printf changed | openssl dgst -sha512 -r | cut -d' ' -f1)" >"$out/SHA512SUMS"
exec $(command -v awk) "\$@"
STUB
  chmod +x "$dir/bin/awk"
  PATH=$dir/bin:$PATH verify cli/v1.0.0 "$out" kubetail-linux-amd64
  [ "$status" -eq 1 ]
  [[ "$output" == *"does not match its line"* ]]
}
