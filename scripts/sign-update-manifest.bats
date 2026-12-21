#!/usr/bin/env bats

setup() {
  # shellcheck source=scripts/lib/ml-dsa-testing.bash
  . "$(dirname "$BATS_TEST_FILENAME")/lib/ml-dsa-testing.bash"
  ml_dsa_skip_unless_supported
  dir=$BATS_TEST_TMPDIR
  scripts="$(dirname "$BATS_TEST_FILENAME")"
  script="$scripts/sign-update-manifest.sh"
  mkdir "$dir/rk" "$dir/out"
  release_test_keys "$dir/rk" previous
  export KUBETAIL_RELEASE_KEYS=$dir/rk/release-keys.json
  export KUBETAIL_UPDATE_KEYS=$dir/update-keys.json
  update_test_pair "$dir" a
  update_test_pair "$dir" b
  update_test_pair "$dir" c
  update_test_keys "$dir" a b
}

# release <version> [<jq filter>] writes desktop/v<version>'s unsigned
# manifest, changed by the filter, to $dir/v<version>/, with SHA512SUMS and its
# signatures by the release key pair, and sets $rel and $manifest.
release() {
  rel=$dir/v$1
  mkdir "$rel"
  manifest=$rel/kubetail-desktop-$1-update-manifest.json
  local entry
  entry=$(jq -n --arg sha "$(printf x | openssl dgst -sha512 -r | cut -d' ' -f1)" \
    '{url: "https://github.com/kubetail-org/kubetail/releases/download/x", size: 1, sha512: $sha, minisign_signature: "SIG"}')
  jq -n --arg v "$1" --argjson e "$entry" \
    '{version: $v, minisign_pubkey: "PUBKEY", platforms: {"darwin-aarch64": $e, "darwin-x86_64": $e, "windows-x86_64": $e, "windows-aarch64": $e}}' |
    jq "${2:-.}" >"$manifest"
  bash "$scripts/write-release-checksums.sh" "desktop/v$1" "$rel" >/dev/null
  rm "$rel"/SHA256SUMS*
}

sign() {
  run bash "$script" desktop "$rel" "${1:-1.2.3}" "$dir/out"
}

# cli_release <version> writes cli/v<version>'s SHA512SUMS, over one binary,
# and its signatures by the release key pair to $dir/cli-v<version>/, sets
# $rel, and makes the CLI's slots, and no longer the desktop's, the ones set.
cli_release() {
  rel=$dir/cli-v$1
  mkdir "$rel"
  printf bytes >"$rel/kubetail-linux-amd64"
  bash "$scripts/write-release-checksums.sh" "cli/v$1" "$rel" >/dev/null
  rm "$rel"/SHA256SUMS*
  unset DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_1 DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_1
  UPDATE_TEST_SECRET=CLI_UPDATE update_test_slot "$dir" 1 a
}

cli_sign() {
  run bash "$script" cli "$rel" "${1:-1.2.3}" "$dir/out"
}

# verify_envelope <pair>...: the envelope is DSSE's, for the desktop's payload
# type, over a payload naming stable, and carries each pair's two signatures
# in order, each key named by its id. The signed bytes are written out here by
# hand, not by dsse.sh, which wrote them. With $cli_version set, the envelope
# is the CLI's, for that version.
verify_envelope() {
  local env=$dir/out/latest.json type=application/vnd.kubetail.desktop-update.v1+json at=0 pair
  if [ -n "${cli_version:-}" ]; then
    type=application/vnd.kubetail.cli-update.v1+json
  fi
  [ "$(ls "$dir/out")" = latest.json ]
  [ "$(jq -r .payloadType "$env")" = "$type" ]
  [ "$(jq '.signatures | length' "$env")" -eq $(($# * 2)) ]
  decode .payload "$dir/payload"
  { printf 'DSSEv1 %s %s %s ' "${#type}" "$type" "$(wc -c <"$dir/payload" | tr -d ' ')"; cat "$dir/payload"; } >"$dir/signed"
  for pair in "$@"; do
    [ "$(jq -c --argjson at "$at" '[.signatures[$at, $at + 1].keyid]' "$env")" = \
      "$(jq -cn --arg ml "$(key_id "$dir/$pair.pub.pem")" --arg ec "$(key_id "$dir/$pair.p384.pub.pem")" '[$ml, $ec]')" ]
    decode ".signatures[$at].sig" "$dir/signed.sig"
    decode ".signatures[$((at + 1))].sig" "$dir/signed.p384.sig"
    openssl pkeyutl -verify -rawin -pubin -inkey "$dir/$pair.pub.pem" -in "$dir/signed" -sigfile "$dir/signed.sig"
    openssl pkeyutl -verify -rawin -digest sha384 -pubin -inkey "$dir/$pair.p384.pub.pem" \
      -in "$dir/signed" -sigfile "$dir/signed.p384.sig"
    at=$((at + 2))
  done
  if [ -n "${cli_version:-}" ]; then
    [ "$(cat "$dir/payload")" = "{\"version\":\"$cli_version\",\"channel\":\"stable\"}" ]
    return
  fi
  [ "$(jq -r .channel "$dir/payload")" = stable ]
  [ "$(jq -c 'del(.channel)' "$dir/payload")" = "$(jq -c . "$manifest")" ]
}

# decode <jq filter> <file>: the envelope's base64 string at the filter,
# decoded to <file>. jq and openssl each read a file: a native Windows
# openssl can lose the end of a long string that jq pipes to it.
decode() {
  jq -j "$1" "$dir/out/latest.json" >"$2.b64"
  openssl base64 -d -A -in "$2.b64" -out "$2"
}

# key_id <public key PEM>: the SHA-256 of its DER.
key_id() {
  openssl pkey -pubin -in "$1" -outform DER | openssl dgst -sha256 -r | cut -d' ' -f1
}

no_envelope() {
  [ -z "$(ls "$dir/out")" ]
}

@test "sign_update_manifest_writes_envelopes_openssl_verifies" {
  release 1.2.3
  sign
  [ "$status" -eq 0 ]
  verify_envelope a
}

@test "sign_update_manifest_refuses_an_envelope_whose_ml_dsa_signature_is_cut_short" {
  release 1.2.3
  # An openssl that cuts a base64 encoding off at 4096 characters and still
  # succeeds. Only an ML-DSA-87 signature's is longer.
  mkdir "$dir/bin"
  cat >"$dir/bin/openssl" <<'EOF'
#!/bin/sh
case "$*" in
"base64 -A") "$OPENSSL" "$@" | head -c 4096 ;;
*) exec "$OPENSSL" "$@" ;;
esac
EOF
  chmod +x "$dir/bin/openssl"
  OPENSSL=$(command -v openssl) PATH="$dir/bin:$PATH" sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"the envelope's ML-DSA-87 signature by slot-1 is 3072 bytes, not 4627"* ]]
  no_envelope
}

@test "sign_update_manifest_refuses_a_prerelease_or_a_leading_zero" {
  for version in 1.2.3-rc.1 01.2.3; do
    release "$version"
    sign "$version"
    [ "$status" -eq 1 ]
    [[ "$output" == *"finals only"* ]]
    no_envelope
  done
}

@test "sign_update_manifest_refuses_a_version_other_than_the_tag" {
  # 1.2.3's manifest under 1.2.4's name.
  release 1.2.3
  cp "$manifest" "$rel/kubetail-desktop-1.2.4-update-manifest.json"
  sign 1.2.4
  [ "$status" -eq 1 ]
  [[ "$output" == *'is version "1.2.3", not 1.2.4'* ]]
  no_envelope

  # A release with no manifest for the version.
  rm "$rel/kubetail-desktop-1.2.4-update-manifest.json"
  sign 1.2.4
  [ "$status" -eq 1 ]
  [[ "$output" == *"is not an unsigned update manifest"* ]]
  no_envelope

  rm -rf "$dir/v1.2.3"
  release 1.2.3 '.version += "\n"'
  sign 1.2.3
  [ "$status" -eq 1 ]
  [[ "$output" == *'is version "1.2.3\n", not 1.2.3'* ]]
  no_envelope
}

@test "sign_update_manifest_refuses_another_shape" {
  for filter in 'del(.platforms["windows-x86_64"].size)' '.platforms["darwin-x86_64"].extra = 1' \
    'del(.platforms["windows-aarch64"])' '.pub_date = "x"' '.platforms["darwin-aarch64"].size = "1"' \
    '.platforms["darwin-aarch64"].size = 1e3' '.platforms["darwin-aarch64"].size = 1.5' \
    '.platforms["darwin-aarch64"].size = 9007199254740992' '.platforms["darwin-aarch64"].sha512 += "\n"'; do
    rm -rf "$dir/v1.2.3"
    release 1.2.3 "$filter"
    sign
    [ "$status" -eq 1 ]
    [[ "$output" == *"is not an unsigned update manifest"* ]]
  done
  no_envelope
}

@test "sign_update_manifest_refuses_a_manifest_the_release_key_did_not_sign_for_the_tag" {
  # Changed after signing.
  release 1.2.3
  jq '.minisign_pubkey = "OTHER"' "$manifest" >"$manifest.tmp" && mv "$manifest.tmp" "$manifest"
  unset DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_1
  sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"does not match its line in SHA512SUMS"* ]]

  # Signed for another tag: 1.2.3's own list, its signatures made for desktop/v1.2.4.
  rm -rf "$dir/v1.2.3"
  release 1.2.3
  printf 'kubetail-release-checksums/1\ndesktop/v1.2.4\nSHA512SUMS\n' | cat - "$dir/v1.2.3/SHA512SUMS" >"$dir/statement"
  openssl pkeyutl -sign -rawin -inkey "$dir/rk/current.pem" -in "$dir/statement" -out "$dir/v1.2.3/SHA512SUMS.sig"
  openssl pkeyutl -sign -rawin -digest sha384 -inkey "$dir/rk/current.p384.pem" -in "$dir/statement" \
    -out "$dir/v1.2.3/SHA512SUMS.p384.sig"
  sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"not one release key pair's signatures for desktop/v1.2.3"* ]]
  no_envelope
}

@test "a manifest signed by the previous release pair passes, and by a pair main dropped or never pinned fails" {
  export RELEASE_MLDSA87_SIGNING_KEY RELEASE_ECDSAP384_SIGNING_KEY
  # Signed by `previous`: sign-release.sh signs with `current`, so swap the
  # slots for the release, then restore them.
  cp "$KUBETAIL_RELEASE_KEYS" "$dir/rk/keys.json"
  release_test_edit_keys "$dir/rk" '{current: .previous, previous: .current}'
  RELEASE_MLDSA87_SIGNING_KEY=$(cat "$dir/rk/previous.pem")
  RELEASE_ECDSAP384_SIGNING_KEY=$(cat "$dir/rk/previous.p384.pem")
  release 1.2.3
  cp "$dir/rk/keys.json" "$KUBETAIL_RELEASE_KEYS"
  sign
  [ "$status" -eq 0 ]

  # main no longer keeps `previous`.
  rm "$dir/out"/*
  release_test_edit_keys "$dir/rk" 'del(.previous)'
  sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"not one release key pair's signatures"* ]]

  # A pair main never pinned.
  rm -rf "$dir/v1.2.3"
  mkdir "$dir/other"
  release_test_keys "$dir/other"
  KUBETAIL_RELEASE_KEYS=$dir/other/release-keys.json release 1.2.3
  sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"not one release key pair's signatures"* ]]
  no_envelope
}

@test "it refuses a placeholder in update-keys.json" {
  release 1.2.3
  update_test_edit_keys "$dir" '.pairs[1].ml_dsa_87 = ""'
  sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"has no ml_dsa_87 key in pair 2"* ]]
  no_envelope
}

@test "sign_update_manifest_refuses_a_slot_holding_one_key_of_a_listed_pair" {
  release 1.2.3
  # Slot 1's ML-DSA-87 key is c's, its ECDSA P-384 key pair 1's.
  DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_1=$(cat "$dir/c.pem")
  sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"slot-1 shares a key with pair 1 of $KUBETAIL_UPDATE_KEYS without being that pair"* ]]

  update_test_keys "$dir" a b
  DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_1=$(cat "$dir/c.p384.pem")
  sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"slot-1 shares a key with pair 1"* ]]

  # A second slot holding one key of the offline pair 2.
  update_test_keys "$dir" a b
  export DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_2 DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_2
  DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_2=$(cat "$dir/c.pem")
  DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_2=$(cat "$dir/b.p384.pem")
  sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"slot-2 shares a key with pair 2"* ]]
  no_envelope
}

@test "sign_update_manifest_refuses_a_key_in_the_wrong_slot" {
  release 1.2.3
  mkdir "$dir/x"
  update_test_pair "$dir/x" swapped
  ecdsa_test_key "$dir/x" p256 P-256
  # Each wrong key with its own public half listed in the field.
  for case in ml_dsa_87:swapped.p384 ecdsa_p384:swapped ecdsa_p384:p256; do
    field=${case%%:*} key=${case#*:}
    update_test_keys "$dir" a b
    update_test_edit_keys "$dir" --arg k "$(ml_dsa_test_der64 "$dir/x/$key.pub.pem")" ".pairs[0].$field = \$k"
    if [ "$field" = ml_dsa_87 ]; then
      DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_1=$(cat "$dir/x/$key.pem")
    else
      DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_1=$(cat "$dir/x/$key.pem")
    fi
    sign
    [ "$status" -eq 1 ]
    [[ "$output" == *"is not an ML-DSA-87 key"* || "$output" == *"is not an ECDSA P-384 key"* ]]
  done

  # And with the listed keys, each secret in the other's slot.
  update_test_keys "$dir" a b
  DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_1=$(cat "$dir/a.p384.pem")
  DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_1=$(cat "$dir/a.pem")
  sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"slot-1's ML-DSA-87 secret is not an ML-DSA-87 key"* ]]
  no_envelope
}

@test "sign_update_manifest_refuses_a_slot_with_one_secret" {
  release 1.2.3
  export DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_2
  DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_2=$(cat "$dir/c.pem")
  sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"slot 2 has one of its two secrets set"* ]]

  # A workflow passes an unset secret as empty.
  export DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_2=
  sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"slot 2 has one of its two secrets set"* ]]

  unset DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_2
  export DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_2
  DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_2=$(cat "$dir/c.p384.pem")
  sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"slot 2 has one of its two secrets set"* ]]
  no_envelope
}

@test "sign_update_manifest_skips_a_slot_whose_secrets_are_both_empty" {
  release 1.2.3
  export DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_2= DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_2=
  sign
  [ "$status" -eq 0 ]
  verify_envelope a
}

@test "sign_update_manifest_refuses_two_slots_sharing_a_key" {
  release 1.2.3
  export DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_2 DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_2
  DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_2=$(cat "$dir/a.pem")
  DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_2=$(cat "$dir/c.p384.pem")
  sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"slot-1 and slot-2 share a key"* ]]

  update_test_slot "$dir" 2 a
  sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"slot-1 and slot-2 share a key"* ]]
  no_envelope
}

@test "sign_update_manifest_refuses_when_no_signing_pair_is_listed" {
  release 1.2.3
  # Slot 1 holds a, which main no longer lists.
  update_test_keys "$dir" b c
  update_test_slot "$dir" 1 a
  sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"no signing pair is in $KUBETAIL_UPDATE_KEYS"* ]]

  unset DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_1 DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_1
  sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"no slot has its two secrets set"* ]]
  no_envelope
}

@test "sign_update_manifest_signs_with_every_slot_set" {
  # Written while A was listed; today main lists B and C, C offline, and A is
  # still set for apps built when it was listed.
  release 1.2.3
  update_test_keys "$dir" b c
  sign
  [ "$status" -eq 0 ]
  verify_envelope b

  # Signed in slot order, whatever order the environment lists them in.
  rm "$dir/out"/*
  update_test_slot "$dir" 1 a
  update_test_slot "$dir" 10 b
  sign
  [ "$status" -eq 0 ]
  verify_envelope a b

  # Both listed pairs signing.
  rm "$dir/out"/*
  update_test_slot "$dir" 1 b
  update_test_slot "$dir" 10 c
  sign
  [ "$status" -eq 0 ]
  verify_envelope b c
}

@test "a slot number with a leading zero is no slot" {
  release 1.2.3
  export DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_02
  DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_02=$(cat "$dir/c.pem")
  sign
  [ "$status" -eq 0 ]
  verify_envelope a
}

@test "a dry run signs with throwaway keys and reads no production key" {
  release 1.2.3
  # A production slot set is ignored.
  update_test_slot "$dir" 2 c
  unset RELEASE_MLDSA87_SIGNING_KEY RELEASE_ECDSAP384_SIGNING_KEY
  export KUBETAIL_UPDATE_KEYS=$dir/missing.json KUBETAIL_RELEASE_KEYS=$dir/missing.json
  run bash "$script" --throwaway-keys "$dir/tk" desktop "$rel" 1.2.3 "$dir/out"
  [ "$status" -eq 0 ]
  run bash "$scripts/check-update-keys.sh" "$dir/tk/update-keys.json"
  [ "$status" -eq 0 ]

  # The envelope is the first throwaway pair's alone, and verifies against it.
  jq -r '.pairs[0].ml_dsa_87' "$dir/tk/update-keys.json" | openssl base64 -d -A |
    openssl pkey -pubin -inform DER -out "$dir/t.pub.pem"
  jq -r '.pairs[0].ecdsa_p384' "$dir/tk/update-keys.json" | openssl base64 -d -A |
    openssl pkey -pubin -inform DER -out "$dir/t.p384.pub.pem"
  verify_envelope t
}

@test "sign_update_manifest_writes_the_clis_envelope_from_the_version" {
  cli_release 1.2.3
  cli_sign
  [ "$status" -eq 0 ]
  cli_version=1.2.3 verify_envelope a
}

@test "the cli signs only with its own slots" {
  cli_release 1.2.3
  unset CLI_UPDATE_MLDSA87_SIGNING_KEY_1 CLI_UPDATE_ECDSAP384_SIGNING_KEY_1
  update_test_slot "$dir" 1 a
  cli_sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"no slot has its two secrets set"* ]]
  no_envelope

  # And the desktop with its own.
  release 1.2.3
  sign
  [ "$status" -eq 0 ]
  verify_envelope a
}

@test "sign_update_manifest_refuses_a_cli_release_whose_statement_does_not_verify" {
  # Valid signatures, made for another tag.
  cli_release 1.2.3
  printf 'kubetail-release-checksums/1\ncli/v1.2.4\nSHA512SUMS\n' | cat - "$rel/SHA512SUMS" >"$dir/statement"
  openssl pkeyutl -sign -rawin -inkey "$dir/rk/current.pem" -in "$dir/statement" -out "$rel/SHA512SUMS.sig"
  openssl pkeyutl -sign -rawin -digest sha384 -inkey "$dir/rk/current.p384.pem" -in "$dir/statement" \
    -out "$rel/SHA512SUMS.p384.sig"
  cli_sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"not one release key pair's signatures for cli/v1.2.3"* ]]
  no_envelope

  # A desktop release's, at the same version.
  rm -rf "$rel"
  release 1.2.3
  cli_sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"not one release key pair's signatures for cli/v1.2.3"* ]]
  no_envelope
}

@test "sign_update_manifest_refuses_a_cli_release_with_no_SHA512SUMS" {
  # As cli/v0.18.3, released before SHA512SUMS was signed.
  mkdir "$dir/cli-v0.18.3"
  rel=$dir/cli-v0.18.3
  cli_sign 0.18.3
  [ "$status" -ne 0 ]
  no_envelope
}

@test "sign_update_manifest_refuses_a_cli_prerelease" {
  cli_release 1.2.3-rc.1
  cli_sign 1.2.3-rc.1
  [ "$status" -eq 1 ]
  [[ "$output" == *"finals only"* ]]
  no_envelope
}

@test "sign_update_manifest_refuses_when_no_cli_signing_pair_is_listed" {
  cli_release 1.2.3
  update_test_keys "$dir" b c
  cli_sign
  [ "$status" -eq 1 ]
  [[ "$output" == *"no signing pair is in $KUBETAIL_UPDATE_KEYS"* ]]
  no_envelope
}

@test "a cli dry run signs with throwaway keys and reads no production key" {
  cli_release 1.2.3
  # The release keys' public halves stay: the dry run verifies the release.
  unset RELEASE_MLDSA87_SIGNING_KEY RELEASE_ECDSAP384_SIGNING_KEY
  export KUBETAIL_UPDATE_KEYS=$dir/missing.json
  run bash "$script" --throwaway-keys "$dir/tk" cli "$rel" 1.2.3 "$dir/out"
  [ "$status" -eq 0 ] || { echo "$output"; return 1; }
  jq -r '.pairs[0].ml_dsa_87' "$dir/tk/update-keys.json" | openssl base64 -d -A |
    openssl pkey -pubin -inform DER -out "$dir/t.pub.pem"
  jq -r '.pairs[0].ecdsa_p384' "$dir/tk/update-keys.json" | openssl base64 -d -A |
    openssl pkey -pubin -inform DER -out "$dir/t.p384.pub.pem"
  cli_version=1.2.3 verify_envelope t
}

@test "another product is a usage error" {
  release 1.2.3
  run bash "$script" dashboard "$rel" 1.2.3 "$dir/out"
  [ "$status" -eq 2 ]
  run bash "$script" "$rel" 1.2.3 "$dir/out"
  [ "$status" -eq 2 ]
}

@test "a cli dry run refuses a release whose signatures were made for another tag" {
  # 1.2.4 ships 1.2.3's list and signatures.
  cli_release 1.2.3
  mkdir "$dir/cli-v1.2.4"
  cp "$rel"/SHA512SUMS* "$dir/cli-v1.2.4/"
  rel=$dir/cli-v1.2.4
  run bash "$script" --throwaway-keys "$dir/tk" cli "$rel" 1.2.4 "$dir/out"
  [ "$status" -eq 1 ]
  [[ "$output" == *"not one release key pair's signatures for cli/v1.2.4"* ]]
  no_envelope
}
