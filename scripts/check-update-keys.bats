#!/usr/bin/env bats

setup() {
  # shellcheck source=scripts/lib/ml-dsa-testing.bash
  . "$(dirname "$BATS_TEST_FILENAME")/lib/ml-dsa-testing.bash"
  ml_dsa_skip_unless_supported
  dir=$BATS_TEST_TMPDIR
  script="$(dirname "$BATS_TEST_FILENAME")/check-update-keys.sh"
  update_test_pair "$dir" a
  update_test_pair "$dir" b
  update_test_pair "$dir" c
  update_test_keys "$dir" a b
}

check() {
  run bash "$script" "$dir/update-keys.json"
}

# set_field <jq path> <value>: changes one field of update-keys.json.
set_field() {
  update_test_edit_keys "$dir" --arg v "$2" "$1 = \$v"
}

@test "a well-formed file passes" {
  check
  [ "$status" -eq 0 ]

  update_test_keys "$dir" a b c
  check
  [ "$status" -eq 0 ]
}

@test "check_update_keys_refuses_placeholders" {
  set_field '.pairs[1].ml_dsa_87' ""
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"has no ml_dsa_87 key in pair 2"* ]]
}

@test "the committed update-keys.json passes" {
  committed="$(dirname "$BATS_TEST_FILENAME")/../apps/desktop/src-tauri/update-keys.json"
  run bash "$script" "$committed"
  [ "$status" -eq 0 ]
}

@test "the CLI's committed update-keys.json fails while it holds placeholders, and passes after" {
  committed="$(dirname "$BATS_TEST_FILENAME")/../cli/internal/updatecheck/update-keys.json"
  run bash "$script" "$committed"
  if jq -e '[.pairs[][]] | any(. == "")' "$committed" >/dev/null; then
    [ "$status" -eq 1 ]
    [[ "$output" == *"has no "*" key in pair "* ]]
  else
    [ "$status" -eq 0 ]
  fi
}

@test "fewer than two pairs fail" {
  update_test_keys "$dir" a
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"lists 1 pairs, not at least two"* ]]

  update_test_edit_keys "$dir" '.pairs = []'
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"lists 0 pairs, not at least two"* ]]
}

@test "a file with no list of pairs fails" {
  for filter in 'del(.pairs)' '.pairs = {}'; do
    update_test_keys "$dir" a b
    update_test_edit_keys "$dir" "$filter"
    check
    [ "$status" -eq 1 ]
    [[ "$output" == *"has no list of pairs"* ]]
  done
}

@test "an ECDSA P-384 key in an ml_dsa_87 field fails" {
  set_field '.pairs[1].ml_dsa_87' "$(ml_dsa_test_der64 "$dir/b.p384.pub.pem")"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"is not an ML-DSA-87 key"* ]]
}

@test "a P-256 key in an ecdsa_p384 field fails" {
  ecdsa_test_key "$dir" p256 P-256
  set_field '.pairs[0].ecdsa_p384' "$(ml_dsa_test_der64 "$dir/p256.pub.pem")"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"is not an ECDSA P-384 key"* ]]
}

@test "check_update_keys_refuses_a_key_shared_between_pairs" {
  update_test_keys "$dir" a b c
  set_field '.pairs[2].ecdsa_p384' "$(ml_dsa_test_der64 "$dir/a.p384.pub.pem")"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"holds one key in pairs 1 and 3"* ]]

  update_test_keys "$dir" a b
  update_test_edit_keys "$dir" '.pairs[1] = .pairs[0]'
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"holds one key in pairs 1 and 2"* ]]
}

@test "unknown fields fail" {
  set_field .current x
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"unknown fields: current"* ]]

  update_test_keys "$dir" a b
  set_field '.pairs[0].ed25519' x
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"unknown pair fields: ed25519"* ]]
}

@test "a file that is not a JSON object fails" {
  echo '[]' >"$dir/update-keys.json"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"is not a JSON object"* ]]
}

@test "a file the CLI's and the desktop's readers refuse fails, though jq reads it" {
  good="$dir/update-keys.json"
  compact=$(jq -c . "$good")
  # A list of placeholders, then the good list: jq keeps the last.
  placeholders=$(jq -c '.pairs |= map(map_values(""))' "$good")
  printf '%s,"pairs":%s}' "${placeholders%\}}" "$(jq -c .pairs "$good")" >"$dir/twice.json"
  [ "$(jq -c . "$dir/twice.json")" = "$compact" ]
  # A key named twice inside a pair, and a second value.
  printf '%s' "${compact/\"ml_dsa_87\":/\"ml_dsa_87\":\"\",\"ml_dsa_87\":}" >"$dir/key-twice.json"
  cat "$good" "$good" >"$dir/two.json"
  for bad in twice key-twice two; do
    run bash "$script" "$dir/$bad.json"
    [ "$status" -eq 1 ]
    [[ "$output" == *"is not one JSON object with each member named once"* ]]
  done
}

@test "a file starting with a byte order mark fails" {
  { printf '\357\273\277' && cat "$dir/update-keys.json"; } >"$dir/bom.json"
  run bash "$script" "$dir/bom.json"
  [ "$status" -eq 1 ]
  [[ "$output" == *"starts with a byte order mark"* ]]
}

@test "a key that is not its DER's base64 alone fails, though openssl decodes it" {
  key=$(jq -r '.pairs[0].ml_dsa_87' "$dir/update-keys.json")
  # The DER's last byte leaves four bits of the last character before the
  # padding unset: setting one is base64 openssl and Go take and the
  # desktop's reader refuses.
  alphabet=ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/
  last=${key:${#key}-3:1}
  prefix=${alphabet%%"$last"*}
  [ "${key: -2}" = "==" ]
  [ $((${#prefix} % 16)) -eq 0 ]
  trailing_bits="${key:0:${#key}-3}${alphabet:${#prefix}+1:1}=="
  # A trailing newline and a NUL, which a shell variable drops.
  for bad in "$key\\n" "\\u0000$key" "$trailing_bits"; do
    update_test_keys "$dir" a b
    update_test_edit_keys "$dir" --argjson k "\"$bad\"" '.pairs[0].ml_dsa_87 = $k'
    check
    [ "$status" -eq 1 ]
    [[ "$output" == *"pair 1 ml_dsa_87 key is not its DER's base64 alone"* ]]
  done
}

@test "a well-formed file passes with a jq that ends its lines with CRLF" {
  # A native Windows jq's output.
  mkdir "$dir/bin"
  real_jq=$(command -v jq)
  printf '#!/usr/bin/env bash\nset -o pipefail\n"%s" "$@" | sed "s/\\$/\\r/"\n' "$real_jq" >"$dir/bin/jq"
  chmod +x "$dir/bin/jq"
  [ "$(PATH="$dir/bin:$PATH" jq -n 1 | od -An -c | tr -d ' ')" = '1\r\n' ]
  PATH="$dir/bin:$PATH" run bash "$script" "$dir/update-keys.json"
  [ "$status" -eq 0 ]
}
