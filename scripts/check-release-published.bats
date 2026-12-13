#!/usr/bin/env bats

setup() {
  script="$(dirname "$BATS_TEST_FILENAME")/check-release-published.sh"
  # A gh that answers the --jq query for $STUB_TAG with $STUB_STATE, or fails
  # when it is "missing".
  mkdir "$BATS_TEST_TMPDIR/bin"
  cat >"$BATS_TEST_TMPDIR/bin/gh" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
[ "$1 $2 $3" = "release view $STUB_TAG" ] || exit 1
if [ "$STUB_STATE" = missing ]; then
  echo "release not found" >&2
  exit 1
fi
echo "$STUB_STATE"
STUB
  chmod +x "$BATS_TEST_TMPDIR/bin/gh"
  PATH=$BATS_TEST_TMPDIR/bin:$PATH
}

@test "check_release_published_passes_a_published_final" {
  for product in cli desktop; do
    STUB_TAG=$product/v1.2.3 STUB_STATE="false false" run bash "$script" "$product" 1.2.3
    [ "$status" -eq 0 ]
  done
}

@test "check_release_published_refuses_a_prerelease" {
  for product in cli desktop; do
    STUB_TAG=$product/v1.2.3 STUB_STATE="false true" run bash "$script" "$product" 1.2.3
    [ "$status" -eq 1 ]
    [[ "$output" == *"$product/v1.2.3 is a draft or a pre-release"* ]]
  done
}

@test "check_release_published_refuses_a_draft" {
  STUB_TAG=cli/v1.2.3 STUB_STATE="true false" run bash "$script" cli 1.2.3
  [ "$status" -eq 1 ]
}

@test "check_release_published_refuses_a_missing_release" {
  STUB_TAG=cli/v1.2.3 STUB_STATE=missing run bash "$script" cli 1.2.3
  [ "$status" -ne 0 ]
}

@test "check_release_published_asks_only_for_the_named_product" {
  STUB_TAG=desktop/v1.2.3 STUB_STATE="false false" run bash "$script" cli 1.2.3
  [ "$status" -ne 0 ]
}

@test "check_release_published_refuses_another_product" {
  STUB_TAG=dashboard/v1.2.3 STUB_STATE="false false" run bash "$script" dashboard 1.2.3
  [ "$status" -eq 2 ]
  run bash "$script" 1.2.3
  [ "$status" -eq 2 ]
}
