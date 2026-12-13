#!/usr/bin/env bats

setup() {
  script="$(dirname "$BATS_TEST_FILENAME")/print-latest-release.sh"
}

latest() {
  run bash "$script" "$1" <<<"$2"
}

@test "print_latest_release_prints_the_highest_stable_version" {
  latest dashboard $'dashboard/v0.9.0\ndashboard/v0.10.0\ndashboard/v0.2.11\ncli/v9.0.0'
  [ "$status" -eq 0 ]
  [ "$output" = 0.10.0 ]
}

@test "print_latest_release_skips_prereleases" {
  latest dashboard $'dashboard/v1.0.0\ndashboard/v1.1.0-rc.1'
  [ "$output" = 1.0.0 ]
}

@test "print_latest_release_matches_the_component_exactly" {
  latest cluster-api $'cluster-api/v1.0.0\ncluster-api-x/v2.0.0\nx/cluster-api/v3.0.0'
  [ "$output" = 1.0.0 ]
}

@test "print_latest_release_prints_nothing_without_a_stable_release" {
  latest dashboard $'dashboard/v1.0.0-rc.1\ncli/v1.0.0'
  [ "$status" -eq 0 ]
  [ -z "$output" ]
}

@test "print_latest_release_fails_when_a_step_fails" {
  mkdir "$BATS_TEST_TMPDIR/bin"
  printf '#!/bin/sh\nexit 1\n' >"$BATS_TEST_TMPDIR/bin/sort"
  chmod +x "$BATS_TEST_TMPDIR/bin/sort"
  PATH="$BATS_TEST_TMPDIR/bin:$PATH" run bash "$script" cli <<<cli/v1.2.3
  [ "$status" -ne 0 ]
}
