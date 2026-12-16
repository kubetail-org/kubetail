#!/usr/bin/env bats

setup() {
  # shellcheck source=scripts/lib/ml-dsa-testing.bash
  . "$(dirname "$BATS_TEST_FILENAME")/lib/ml-dsa-testing.bash"
  ml_dsa_skip_unless_supported
  dir=$BATS_TEST_TMPDIR
  scripts="$(dirname "$BATS_TEST_FILENAME")"
  release_test_keys "$dir"
  export KUBETAIL_RELEASE_KEYS="$dir/release-keys.json"
  # Assets named as a desktop release names them.
  assets="$dir/assets"
  mkdir "$assets"
  for name in kubetail-desktop-1.2.3-linux-amd64.deb kubetail-desktop-1.2.3-darwin-universal.dmg \
    kubetail-desktop-1.2.3-update-manifest.json; do
    echo "$name" >"$assets/$name"
  done
}

write() {
  run bash "$scripts/write-release-checksums.sh" "$@"
}

# statement_verifies <list> <name>: whether both of the list's signatures
# verify, with the committed current pair, over the statement for
# desktop/v1.2.3 that names the list <name>.
statement_verifies() {
  { printf 'kubetail-release-checksums/1\ndesktop/v1.2.3\n%s\n' "$2"; cat "$assets/$1"; } >"$dir/statement"
  openssl pkeyutl -verify -rawin -pubin -inkey "$dir/current.pub.pem" -in "$dir/statement" \
    -sigfile "$assets/$1.sig" >/dev/null 2>&1 &&
    openssl pkeyutl -verify -rawin -digest sha384 -pubin -inkey "$dir/current.p384.pub.pem" \
      -in "$dir/statement" -sigfile "$assets/$1.p384.sig" >/dev/null 2>&1
}

@test "write_release_checksums_signs_each_list" {
  write desktop/v1.2.3 "$assets"
  [ "$status" -eq 0 ]
  for name in kubetail-desktop-1.2.3-linux-amd64.deb kubetail-desktop-1.2.3-darwin-universal.dmg \
    kubetail-desktop-1.2.3-update-manifest.json; do
    run bash "$scripts/verify-release-checksums.sh" desktop/v1.2.3 "$assets" "$name"
    [ "$status" -eq 0 ]
  done
  statement_verifies SHA256SUMS SHA256SUMS
  run grep -q 'SUMS' "$assets/SHA256SUMS" "$assets/SHA512SUMS"
  [ "$status" -ne 0 ]
}

@test "the lists are what sha256sum and sha512sum check" {
  command -v sha256sum >/dev/null || skip "no sha256sum"
  write desktop/v1.2.3 "$assets"
  [ "$status" -eq 0 ]
  (cd "$assets" && sha256sum -c SHA256SUMS && sha512sum -c SHA512SUMS)
}

@test "release_checksums_signature_names_its_list" {
  write desktop/v1.2.3 "$assets"
  [ "$status" -eq 0 ]
  # The same list and tag under the other list's name: only the name differs.
  for list in SHA256SUMS SHA512SUMS; do
    for name in SHA256SUMS SHA512SUMS; do
      for sig in sig p384.sig; do
        { printf 'kubetail-release-checksums/1\ndesktop/v1.2.3\n%s\n' "$name"; cat "$assets/$list"; } >"$dir/statement"
        if [ "$sig" = sig ]; then
          run openssl pkeyutl -verify -rawin -pubin -inkey "$dir/current.pub.pem" -in "$dir/statement" \
            -sigfile "$assets/$list.sig"
        else
          run openssl pkeyutl -verify -rawin -digest sha384 -pubin -inkey "$dir/current.p384.pub.pem" \
            -in "$dir/statement" -sigfile "$assets/$list.p384.sig"
        fi
        if [ "$name" = "$list" ]; then
          [ "$status" -eq 0 ]
        else
          [ "$status" -ne 0 ]
        fi
      done
    done
  done
}

@test "write_release_checksums_refuses_a_tag_that_is_not_a_release_tag" {
  write dashboard/v1.2.3 "$assets"
  [ "$status" -eq 1 ]
  write $'desktop/v1.2.3\nmain' "$assets"
  [ "$status" -eq 1 ]
  [ ! -e "$assets/SHA512SUMS" ]
}

@test "a file that cannot be hashed writes no list" {
  mkdir "$dir/bin"
  printf '#!/bin/sh\n[ "$1" = dgst ] && exit 1\nexec "%s" "$@"\n' "$(command -v openssl)" >"$dir/bin/openssl"
  chmod +x "$dir/bin/openssl"
  PATH="$dir/bin:$PATH" write desktop/v1.2.3 "$assets"
  [ "$status" -ne 0 ]
  [ ! -e "$assets/SHA256SUMS" ]
  [ ! -e "$assets/SHA256SUMS.sig" ]
}

@test "a directory that already holds a list fails" {
  touch "$assets/SHA256SUMS"
  write desktop/v1.2.3 "$assets"
  [ "$status" -eq 1 ]
  [[ "$output" == *"already holds SHA256SUMS"* ]]
}

@test "a key that is not current writes no signature" {
  ecdsa_test_key "$dir" other
  RELEASE_ECDSAP384_SIGNING_KEY=$(cat "$dir/other.pem") write desktop/v1.2.3 "$assets"
  [ "$status" -eq 1 ]
  [ -z "$(find "$assets" -name 'SHA*')" ]
}

@test "throwaway keys sign without the release keys" {
  KUBETAIL_RELEASE_KEYS='' RELEASE_MLDSA87_SIGNING_KEY='' RELEASE_ECDSAP384_SIGNING_KEY='' \
    write --throwaway-keys desktop/v1.2.3 "$assets"
  [ "$status" -eq 0 ]
  for list in SHA256SUMS SHA512SUMS; do
    [ -s "$assets/$list.sig" ]
    [ -s "$assets/$list.p384.sig" ]
  done
  # The committed keys never made them.
  run statement_verifies SHA512SUMS SHA512SUMS
  [ "$status" -ne 0 ]
}
