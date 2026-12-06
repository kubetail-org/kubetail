#!/usr/bin/env bats

setup() {
  # shellcheck source=scripts/lib/ml-dsa-testing.bash
  . "$(dirname "$BATS_TEST_FILENAME")/lib/ml-dsa-testing.bash"
  ml_dsa_skip_unless_supported
  dir=$BATS_TEST_TMPDIR
  script="$(dirname "$BATS_TEST_FILENAME")/plan-updater-upload.sh"
  mkdir "$dir/live" "$dir/new"
  update_test_pair "$dir" a
  update_test_pair "$dir" b
  update_test_pair "$dir" c
  # B is current, C the standby; A is retired or kept as the previous pair.
  update_test_keys "$dir" b c
  A=latest-$(cat "$dir/a.id").json
  B=latest-$(cat "$dir/b.id").json
}

# envelope <dir> <name> <version>: an envelope whose signed bytes name the
# version. The planner checks no signature: sign did.
envelope() {
  jq -n --arg m "$(jq -cn --arg v "$3" '{version: $v}' | openssl base64 -A)" \
    '{manifest: $m, ml_dsa_87_signature: "", ecdsa_p384_signature: ""}' >"$1/$2"
}

plan() {
  run bash "$script" "$dir/update-keys.json" "$dir/live" "$dir/new" "$1" "${2:-1.2.0}" "${3:-false}"
}

@test "plan_updater_upload_deletes_a_retired_keys_manifest" {
  envelope "$dir/live" "$A" 1.1.0
  envelope "$dir/live" "$B" 1.1.0
  envelope "$dir/new" "$B" 1.2.0
  plan "$B"
  [ "$status" -eq 0 ]
  [ "$(grep -v '^live ' <<<"$output")" = "upload $B
delete $A" ]
}

@test "envelopes for every live name delete nothing, and nothing uploaded is deleted" {
  envelope "$dir/live" "$A" 1.1.0
  envelope "$dir/live" "$B" 1.1.0
  envelope "$dir/new" "$A" 1.2.0
  envelope "$dir/new" "$B" 1.2.0
  plan "$B $A"
  [ "$status" -eq 0 ]
  [[ "$output" == *"upload $A"* && "$output" == *"upload $B"* ]]
  [[ "$output" != *delete* ]]
}

@test "plan_updater_upload_refuses_a_rollback_across_a_rotation" {
  envelope "$dir/live" "$A" 1.2.0
  envelope "$dir/new" "$B" 1.1.0
  plan "$B" 1.1.0
  [ "$status" -eq 1 ]
  [[ "$output" == *"1.2.0 is live, newer than 1.1.0"* ]]
  [[ "$output" != *upload* && "$output" != *delete* ]]

  plan "$B" 1.1.0 true
  [ "$status" -eq 0 ]
  [ "$(grep -v '^live \|^replacing ' <<<"$output")" = "upload $B
delete $A" ]
}

@test "the same version as the highest live one is no rollback" {
  envelope "$dir/live" "$B" 1.2.0
  envelope "$dir/new" "$B" 1.2.0
  plan "$B"
  [ "$status" -eq 0 ]
  [[ "$output" == *"upload $B"* ]]
}

@test "the first publication has nothing live" {
  envelope "$dir/new" "$B" 1.2.0
  plan "$B"
  [ "$status" -eq 0 ]
  [ "$output" = "upload $B" ]
}

@test "a live envelope whose version cannot be read needs force, and is then deleted" {
  echo '{"version": "9.9.9"}' >"$dir/live/$A"
  envelope "$dir/new" "$B" 1.2.0
  plan "$B"
  [ "$status" -eq 1 ]
  [[ "$output" == *"live $A names no version"* ]]

  plan "$B" 1.2.0 true
  [ "$status" -eq 0 ]
  [ "$output" = "upload $B
delete $A" ]
}

@test "plan_updater_upload_refuses_an_incomplete_handoff" {
  envelope "$dir/live" "$A" 1.1.0
  envelope "$dir/live" "$B" 1.1.0

  # An empty envelope directory.
  plan "$B $A"
  [ "$status" -eq 1 ]
  [[ "$output" != *upload* && "$output" != *delete* ]]

  # Only the previous pair's envelope, as sign named it.
  envelope "$dir/new" "$A" 1.2.0
  plan "$A"
  [ "$status" -eq 1 ]
  [[ "$output" == *"no envelope for the current pair"* ]]
  [[ "$output" != *upload* && "$output" != *delete* ]]

  # Only the current pair's, when sign named both.
  rm "$dir/new"/*
  envelope "$dir/new" "$B" 1.2.0
  plan "$B $A"
  [ "$status" -eq 1 ]
  [[ "$output" != *upload* && "$output" != *delete* ]]

  # An envelope of another version.
  envelope "$dir/new" "$B" 1.1.9
  plan "$B"
  [ "$status" -eq 1 ]
  [[ "$output" == *"is version 1.1.9, not 1.2.0"* ]]
  [[ "$output" != *upload* && "$output" != *delete* ]]
}

@test "an extra envelope or one misnamed fails" {
  envelope "$dir/new" "$B" 1.2.0
  envelope "$dir/new" "$A" 1.2.0
  plan "$B"
  [ "$status" -eq 1 ]

  rm "$dir/new/$A"
  envelope "$dir/new" latest-x.json 1.2.0
  plan "$B latest-x.json"
  [ "$status" -eq 1 ]
  [[ "$output" == *"not an envelope name: latest-x.json"* ]]
}

@test "a prerelease or a malformed force fails" {
  envelope "$dir/new" "$B" 1.2.0
  plan "$B" 1.2.0-rc.1
  [ "$status" -eq 1 ]
  plan "$B" 1.2.0 yes
  [ "$status" -eq 2 ]
}
