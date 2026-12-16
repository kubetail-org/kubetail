#!/usr/bin/env bats

# A repo with one tracked bats file and this script.
setup() {
  repo="$BATS_TEST_TMPDIR/repo"
  mkdir -p "$repo/scripts"
  cp "$(dirname "$BATS_TEST_FILENAME")/check-bats-negations.sh" "$repo/scripts/"
  cat >"$repo/scripts/a.bats" <<'BATS'
@test "a" {
  run false
  [ "$status" -ne 0 ]
  [ ! -e missing ]
}
BATS
  git -C "$repo" init -q
  git -C "$repo" add .
}

check() {
  run sh "$repo/scripts/check-bats-negations.sh"
}

@test "bats files without a leading ! pass" {
  check
  [ "$status" -eq 0 ]
  [ -z "$output" ]
}

@test "a line that starts with ! fails and is named" {
  printf '@test "b" {\n  ! false\n  true\n}\n' >"$repo/scripts/b.bats"
  git -C "$repo" add scripts/b.bats
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"scripts/b.bats:2:  ! false"* ]]
  [[ "$output" == *'Use `run <command>`'* ]]
}

@test "a lone ! at the end of a line fails" {
  printf '@test "c" {\n  !\n}\n' >"$repo/scripts/c.bats"
  git -C "$repo" add scripts/c.bats
  check
  [ "$status" -eq 1 ]
}

@test "an untracked bats file is not checked" {
  printf '@test "d" {\n  ! false\n}\n' >"$repo/scripts/d.bats"
  check
  [ "$status" -eq 0 ]
}
