#!/usr/bin/env bats

setup() {
  script="$(dirname "$BATS_TEST_FILENAME")/download-live-update-envelope.sh"
  # An aws that lists $STUB_KEYS, or the file $STUB_KEYS_FILE, or fails when
  # $STUB_KEYS is "fail", and copies each object as its key, failing on
  # $STUB_CP_FAIL.
  mkdir "$BATS_TEST_TMPDIR/bin"
  cat >"$BATS_TEST_TMPDIR/bin/aws" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
case "$1 $2" in
"s3api list-objects-v2")
  if [ -n "${STUB_KEYS_FILE:-}" ]; then
    cat "$STUB_KEYS_FILE"
    exit
  fi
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

@test "download_live_update_envelope_fetches_the_envelope" {
  STUB_KEYS=desktop/stable/latest.json run bash "$script" bucket desktop/stable "$live"
  [ "$status" -eq 0 ]
  [ "$(ls "$live")" = latest.json ]
  [ "$(cat "$live/latest.json")" = desktop/stable/latest.json ]
}

@test "download_live_update_envelope_fetches_the_envelope_listed_before_many_longer_keys" {
  # latest.json sorts first, so a match that stopped reading there would leave
  # far more than a pipe's buffer of keys unread. They go in a file: Linux
  # refuses an environment variable over 128 KiB.
  keys=desktop/stable/latest.json
  for i in $(seq 5000); do keys+=$'\t'desktop/stable/latest.json.bak-$i; done
  printf '%s\n' "$keys" >"$BATS_TEST_TMPDIR/keys"
  STUB_KEYS_FILE=$BATS_TEST_TMPDIR/keys run bash "$script" bucket desktop/stable "$live"
  [ "$status" -eq 0 ]
  [ "$(ls "$live")" = latest.json ]
}

@test "a longer key under the prefix is no envelope" {
  STUB_KEYS=$'desktop/stable/latest.json.bak\tdesktop/stable/latest.json/old' \
    run bash "$script" bucket desktop/stable "$live"
  [ "$status" -eq 0 ]
  [ -z "$(ls -A "$live")" ]
}

@test "an empty listing leaves an empty directory" {
  STUB_KEYS=None run bash "$script" bucket desktop/stable "$live"
  [ "$status" -eq 0 ]
  [ -d "$live" ]
  [ -z "$(ls -A "$live")" ]
}

@test "download_live_update_envelope_fails_when_the_listing_fails" {
  STUB_KEYS=fail run bash "$script" bucket desktop/stable "$live"
  [ "$status" -ne 0 ]
  [[ "$output" == *AccessDenied* ]]
}

@test "a download that fails fails the script" {
  STUB_KEYS=desktop/stable/latest.json STUB_CP_FAIL=desktop/stable/latest.json \
    run bash "$script" bucket desktop/stable "$live"
  [ "$status" -ne 0 ]
}
