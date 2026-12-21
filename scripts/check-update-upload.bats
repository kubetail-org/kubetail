#!/usr/bin/env bats

setup() {
  dir=$BATS_TEST_TMPDIR
  script="$(dirname "$BATS_TEST_FILENAME")/check-update-upload.sh"
  mkdir "$dir/live" "$dir/new"
  # The check hashes the keys and reads none, so any bytes stand for one.
  jq -n --arg ml "$(printf ml | openssl base64 -A)" --arg ec "$(printf ec | openssl base64 -A)" \
    --arg ml2 "$(printf ml2 | openssl base64 -A)" --arg ec2 "$(printf ec2 | openssl base64 -A)" \
    '{pairs: [{ml_dsa_87: $ml, ecdsa_p384: $ec}, {ml_dsa_87: $ml2, ecdsa_p384: $ec2}]}' >"$dir/update-keys.json"
  ML=$(printf ml | openssl dgst -sha256 -r | cut -c1-64)
  EC=$(printf ec | openssl dgst -sha256 -r | cut -c1-64)
  ML2=$(printf ml2 | openssl dgst -sha256 -r | cut -c1-64)
  EC2=$(printf ec2 | openssl dgst -sha256 -r | cut -c1-64)
  PRODUCT=desktop
  TYPE=application/vnd.kubetail.desktop-update.v1+json
}

# as_cli: the checks that follow are the CLI's.
as_cli() {
  PRODUCT=cli
  TYPE=application/vnd.kubetail.cli-update.v1+json
}

# envelope <dir> <version>: an envelope whose payload names the version, with
# a signature under each key id of the first listed pair. The check verifies
# none: sign made them.
envelope() {
  jq -n --arg p "$(jq -cn --arg v "$2" '{version: $v}' | openssl base64 -A)" --arg ml "$ML" --arg ec "$EC" --arg type "$TYPE" \
    '{payloadType: $type, payload: $p,
      signatures: [{keyid: $ml, sig: "c2ln"}, {keyid: $ec, sig: "c2ln"}]}' >"$1/latest.json"
}

# edit <jq filter>: changes the new envelope.
edit() {
  jq "$1" "$dir/new/latest.json" >"$dir/new/latest.json.tmp"
  mv "$dir/new/latest.json.tmp" "$dir/new/latest.json"
}

check() {
  run bash "$script" "$PRODUCT" "$dir/update-keys.json" "$dir/live" "$dir/new" "${1:-1.2.0}" "${2:-false}"
}

@test "check_update_upload_passes_a_newer_version" {
  envelope "$dir/live" 1.1.0
  envelope "$dir/new" 1.2.0
  check
  [ "$status" -eq 0 ]
  [ -z "$output" ]
}

@test "the first publication has nothing live" {
  envelope "$dir/new" 1.2.0
  check
  [ "$status" -eq 0 ]
}

@test "the live version may be published again" {
  envelope "$dir/live" 1.2.0
  envelope "$dir/new" 1.2.0
  check
  [ "$status" -eq 0 ]
}

@test "check_update_upload_refuses_a_rollback_without_force" {
  envelope "$dir/live" 1.10.0
  envelope "$dir/new" 1.2.0
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"1.10.0 is live, newer than 1.2.0"* ]]

  check 1.2.0 true
  [ "$status" -eq 0 ]
  [[ "$output" == *"replacing live 1.10.0 with 1.2.0"* ]]
}

@test "check_update_upload_needs_force_over_a_live_envelope_that_names_no_final" {
  envelope "$dir/new" 1.2.0
  for live in none 0.bad 01.2.0 1.2.0-rc.1; do
    if [ "$live" = none ]; then
      echo '{}' >"$dir/live/latest.json"
    else
      envelope "$dir/live" "$live"
    fi
    check
    [ "$status" -eq 1 ]
    [[ "$output" == *"the live envelope names no desktop final ($live)"* ]]

    check 1.2.0 true
    [ "$status" -eq 0 ]
  done
}

@test "an envelope for another version fails" {
  envelope "$dir/new" 1.3.0
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *'latest.json is version "1.3.0", not 1.2.0'* ]]

  envelope "$dir/new" $'1.2.0\n'
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *'latest.json is version "1.2.0\n", not 1.2.0'* ]]

  echo '{}' >"$dir/new/latest.json"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"latest.json is version unreadable, not 1.2.0"* ]]
}

@test "check_update_upload_refuses_an_envelope_no_listed_pair_signed" {
  for filter in '.signatures = []' 'del(.signatures[0])' 'del(.signatures[1])' \
    '.signatures[1].keyid = .signatures[0].keyid' '.signatures[0].sig = ""' \
    ".signatures[1].keyid = \"$EC2\""; do
    envelope "$dir/new" 1.2.0
    edit "$filter"
    check
    [ "$status" -eq 1 ]
    [[ "$output" == *"carries no signature by both keys of a pair"* ]]
  done
}

@test "check_update_upload_hashes_a_key_openssl_would_cut_short_from_a_pipe" {
  # A key of an ML-DSA-87 public key's 2,592 bytes, and an openssl that reads
  # only the first 1,024 bytes of any pipe, as a native Windows openssl can
  # when Git Bash writes a key in parts.
  head -c 2592 /dev/zero | tr '\0' k >"$dir/long.der"
  jq -n --arg ml "$(openssl base64 -A <"$dir/long.der")" --arg ec "$(printf ec | openssl base64 -A)" \
    '{pairs: [{ml_dsa_87: $ml, ecdsa_p384: $ec}]}' >"$dir/update-keys.json"
  ML=$(openssl dgst -sha256 -r <"$dir/long.der" | cut -c1-64)
  mkdir "$dir/bin" "$dir/tmp"
  cat >"$dir/bin/openssl" <<'SH'
#!/bin/sh
if [ -p /dev/stdin ]; then
  head -c 1024 | "$OPENSSL" "$@"
else
  exec "$OPENSSL" "$@"
fi
SH
  chmod +x "$dir/bin/openssl"
  envelope "$dir/new" 1.2.0
  # stdin is no pipe, so only a pipe the script makes reaches the stub as one.
  OPENSSL=$(command -v openssl) PATH="$dir/bin:$PATH" TMPDIR=$dir/tmp check </dev/null
  [ "$status" -eq 0 ] || { echo "$output"; return 1; }
  [ -z "$(ls -A "$dir/tmp")" ]
}

@test "check_update_upload_refuses_a_key_it_cannot_decode" {
  # An openssl that fails to decode the second key, leaving the first key's
  # DER behind, and an envelope the first key alone signed.
  mkdir "$dir/bin"
  cat >"$dir/bin/openssl" <<'SH'
#!/bin/sh
if [ "$1" = base64 ]; then
  [ -e "$STATE/decoded" ] && exit 1
  touch "$STATE/decoded"
fi
exec "$OPENSSL" "$@"
SH
  chmod +x "$dir/bin/openssl"
  envelope "$dir/new" 1.2.0
  edit 'del(.signatures[1])'
  STATE=$dir OPENSSL=$(command -v openssl) PATH="$dir/bin:$PATH" check
  [ "$status" -eq 1 ]
  [[ "$output" == *"cannot hash a key $dir/update-keys.json lists"* ]]
}

@test "check_update_upload_passes_an_envelope_any_listed_pair_signed" {
  # The second pair alone.
  envelope "$dir/new" 1.2.0
  edit ".signatures = [{keyid: \"$ML2\", sig: \"c2ln\"}, {keyid: \"$EC2\", sig: \"c2ln\"}]"
  check
  [ "$status" -eq 0 ]

  # The first pair beside a pair no longer listed.
  envelope "$dir/new" 1.2.0
  edit '.signatures += [{keyid: "00", sig: "c2ln"}, {keyid: "01", sig: "c2ln"}]'
  check
  [ "$status" -eq 0 ]
}

@test "check_update_upload_reads_a_payload_in_either_base64_alphabet" {
  # A payload whose standard base64 holds both + and /.
  for live in "$dir/live" "$dir/new"; do
    jq -n --arg p "$(printf '{"version":"1.2.0","x":"\xfb\xff\xbf"}' | openssl base64 -A | tr '+/' '-_')" \
      --arg ml "$ML" --arg ec "$EC" \
      '{payloadType: "application/vnd.kubetail.desktop-update.v1+json", payload: $p,
        signatures: [{keyid: $ml, sig: "c2ln"}, {keyid: $ec, sig: "c2ln"}]}' >"$live/latest.json"
    grep -q '[-_]' "$live/latest.json"
  done
  check
  [ "$status" -eq 0 ]
}

@test "check_update_upload_refuses_an_envelope_larger_than_the_app_reads" {
  envelope "$dir/new" 1.2.0
  edit '.padding = ""'
  pad=$((65536 - $(wc -c <"$dir/new/latest.json")))
  # jq builds the padding: Windows refuses a command line over 32 KiB.
  edit ".padding = \"x\" * $pad"
  [ "$(wc -c <"$dir/new/latest.json")" -eq 65536 ]
  check
  [ "$status" -eq 0 ]

  edit '.padding += "x"'
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"latest.json is 65537 bytes, over the 65536 the desktop reads"* ]]
}

@test "an envelope of another payload type fails" {
  envelope "$dir/new" 1.2.0
  edit '.payloadType = "application/vnd.kubetail.cli-update.v1+json"'
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"is of type application/vnd.kubetail.cli-update.v1+json"* ]]
}

@test "a missing or extra envelope fails" {
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"holds nothing, not latest.json alone"* ]]

  envelope "$dir/new" 1.2.0
  cp "$dir/new/latest.json" "$dir/new/latest-old.json"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"holds latest-old.json latest.json, not latest.json alone"* ]]
}

@test "a prerelease, a leading zero or a malformed force fails" {
  envelope "$dir/new" 1.2.0
  for version in 1.2.0-rc.1 01.2.0 1.02.0; do
    check "$version"
    [ "$status" -eq 1 ]
    [[ "$output" == *"not a desktop final"* ]]
  done

  check 1.2.0 yes
  [ "$status" -eq 2 ]
}

@test "the wrong number of arguments or another product is a usage error" {
  run bash "$script" desktop "$dir/update-keys.json" "$dir/live"
  [ "$status" -eq 2 ]
  envelope "$dir/new" 1.2.0
  PRODUCT=dashboard check
  [ "$status" -eq 2 ]
}

@test "check_update_upload_refuses_a_cli_rollback_without_force" {
  as_cli
  envelope "$dir/live" 1.10.0
  envelope "$dir/new" 1.2.0
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"1.10.0 is live, newer than 1.2.0"* ]]

  check 1.2.0 true
  [ "$status" -eq 0 ]
  [[ "$output" == *"replacing live 1.10.0 with 1.2.0"* ]]

  envelope "$dir/new" 1.11.0
  check 1.11.0
  [ "$status" -eq 0 ]
}

@test "check_update_upload_refuses_the_other_products_payload_type" {
  as_cli
  envelope "$dir/new" 1.2.0
  edit '.payloadType = "application/vnd.kubetail.desktop-update.v1+json"'
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"is of type application/vnd.kubetail.desktop-update.v1+json, not application/vnd.kubetail.cli-update.v1+json"* ]]
}

@test "a cli envelope larger than the CLI reads fails" {
  as_cli
  envelope "$dir/new" 1.2.0
  edit '.padding = ""'
  pad=$((65537 - $(wc -c <"$dir/new/latest.json")))
  edit ".padding = \"x\" * $pad"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"over the 65536 the cli reads"* ]]
}
