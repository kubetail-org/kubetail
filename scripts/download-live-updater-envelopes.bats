#!/usr/bin/env bats

setup() {
  script="$(dirname "$BATS_TEST_FILENAME")/download-live-updater-envelopes.sh"
  # An aws that lists $STUB_KEYS, or fails when it is "fail", and copies each
  # object as its key, failing on $STUB_CP_FAIL.
  mkdir "$BATS_TEST_TMPDIR/bin"
  cat >"$BATS_TEST_TMPDIR/bin/aws" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
case "$1 $2" in
"s3api list-objects-v2")
  if [ "$STUB_KEYS" = fail ]; then
    echo "An error occurred (AccessDenied) when calling the ListObjectsV2 operation" >&2
    exit 254
  fi
  printf '%s\n' "$STUB_KEYS"
  ;;
"s3 cp")
  key=${3#s3://*/}
  [ "$key" != "${STUB_CP_FAIL:-}" ] || exit 1
  echo "$key" >"$4"
  ;;
*) exit 1 ;;
esac
STUB
  chmod +x "$BATS_TEST_TMPDIR/bin/aws"
  PATH=$BATS_TEST_TMPDIR/bin:$PATH
  live=$BATS_TEST_TMPDIR/live
}

@test "download_live_updater_envelopes_fetches_each_listed_envelope" {
  STUB_KEYS=$'desktop/stable/latest-AAAAAAAAAAAAAAAA.json\tdesktop/stable/latest-BBBBBBBBBBBBBBBB.json\ndesktop/stable/latest-CCCCCCCCCCCCCCCC.json' \
    run bash "$script" bucket desktop/stable "$live"
  [ "$status" -eq 0 ]
  [ "$(ls "$live" | wc -l | tr -d ' ')" -eq 3 ]
  [ "$(cat "$live/latest-BBBBBBBBBBBBBBBB.json")" = desktop/stable/latest-BBBBBBBBBBBBBBBB.json ]
}

@test "a nested or misnamed key is skipped, so it cannot stand in for an envelope" {
  STUB_KEYS=$'desktop/stable/latest-AAAAAAAAAAAAAAAA.json\tdesktop/stable/latest-backup/latest-AAAAAAAAAAAAAAAA.json\tdesktop/stable/latest-old.json\tdesktop/stable/latest-aaaaaaaaaaaaaaaa.json' \
    run bash "$script" bucket desktop/stable "$live"
  [ "$status" -eq 0 ]
  [ "$(ls "$live")" = latest-AAAAAAAAAAAAAAAA.json ]
  [ "$(cat "$live/latest-AAAAAAAAAAAAAAAA.json")" = desktop/stable/latest-AAAAAAAAAAAAAAAA.json ]
  [[ "$output" == *"skipping desktop/stable/latest-backup/latest-AAAAAAAAAAAAAAAA.json"* ]]
}

@test "an empty listing leaves an empty directory" {
  STUB_KEYS=None run bash "$script" bucket desktop/stable "$live"
  [ "$status" -eq 0 ]
  [ -d "$live" ]
  [ -z "$(ls -A "$live")" ]
}

@test "download_live_updater_envelopes_fails_when_the_listing_fails" {
  STUB_KEYS=fail run bash "$script" bucket desktop/stable "$live"
  [ "$status" -ne 0 ]
  [[ "$output" == *AccessDenied* ]]
}

@test "a download that fails fails the script" {
  STUB_KEYS=$'desktop/stable/latest-AAAAAAAAAAAAAAAA.json\tdesktop/stable/latest-BBBBBBBBBBBBBBBB.json' \
    STUB_CP_FAIL=desktop/stable/latest-AAAAAAAAAAAAAAAA.json \
    run bash "$script" bucket desktop/stable "$live"
  [ "$status" -ne 0 ]
}
