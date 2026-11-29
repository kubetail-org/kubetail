#!/usr/bin/env bats

# stress.sh runs from a copy in a temporary tree, so its stress/ lands there,
# with go and jq stubbed: go logs each call with its directory and
# SSH_AUTH_SOCK, and its test exits with $GO_TEST_STATUS.
setup() {
  tree="$BATS_TEST_TMPDIR/tree"
  bin="$BATS_TEST_TMPDIR/bin"
  mkdir -p "$tree/scripts" "$bin"
  cp "$BATS_TEST_DIRNAME/stress.sh" "$tree/scripts/"
  export GO_LOG="$BATS_TEST_TMPDIR/go.log" GO_TEST_STATUS=0
  cat >"$bin/go" <<'EOF'
#!/bin/sh
echo "go $* (in ${PWD##*/tree}, SSH_AUTH_SOCK=${SSH_AUTH_SOCK-unset})" >>"$GO_LOG"
case "$*" in
*" test "* | test*)
  echo '{"Action":"pass"}'
  exit "$GO_TEST_STATUS"
  ;;
esac
EOF
  printf '#!/bin/sh\ncat\n' >"$bin/jq"
  chmod +x "$bin/go" "$bin/jq"
  PATH="$bin:$PATH"
  export CPU=4 COUNT=3 RACE=true STRESS_ID=cli-ubuntu-24.04-race-cpu4
  export SSH_AUTH_SOCK=/agent.sock
  unset KUBETAIL_REQUIRE_SANDBOX
}

@test "an unknown area fails" {
  run bash "$tree/scripts/stress.sh" nope
  [ "$status" -eq 2 ]
  [[ "$output" == *"usage:"* ]]
}

@test "a missing variable fails" {
  unset COUNT
  run bash "$tree/scripts/stress.sh" cli
  [ "$status" -ne 0 ]
  [[ "$output" == *"COUNT"* ]]
}

@test "a Go area runs its tests under stress with the race detector, then the report" {
  run bash "$tree/scripts/stress.sh" cli
  [ "$status" -eq 0 ]
  grep -qx -- "go -C . test -race -cpu 4 -shuffle=on -count=3 -timeout 90m -json ./cli/... ./dashboard/... (in , SSH_AUTH_SOCK=/agent.sock)" "$GO_LOG"
  grep -q -- "go run ./scripts/stress.go -cpu 4 -count 3 -race=true -runner cli-ubuntu-24.04-race-cpu4 -env  stress/stress.json" "$GO_LOG"
  [ -s "$tree/stress/stress.json" ]
}

@test "RACE=false runs without the race detector" {
  RACE=false run bash "$tree/scripts/stress.sh" libs
  [ "$status" -eq 0 ]
  grep -q -- "go -C . test -cpu 4 -shuffle=on -count=3 -timeout 90m -json ./libs/go-common/... " "$GO_LOG"
}

@test "the sidecar runs in its module with SSH_AUTH_SOCK empty" {
  run bash "$tree/scripts/stress.sh" desktop-sidecar
  [ "$status" -eq 0 ]
  grep -q -- "go -C apps/desktop/sidecar test -race .* ./... (in , SSH_AUTH_SOCK=)" "$GO_LOG"
}

@test "a failing test fails the run after the report is written" {
  GO_TEST_STATUS=1 run bash "$tree/scripts/stress.sh" cluster-api
  [ "$status" -eq 1 ]
  grep -q -- "go run ./scripts/stress.go " "$GO_LOG"
}

@test "the first line replays the run, each value quoted" {
  STRESS_ID='x $(id)' run bash "$tree/scripts/stress.sh" cli
  [ "$status" -eq 0 ]
  [ "${lines[0]}" = 'CPU=4 COUNT=3 RACE=true STRESS_ID=x\ \$\(id\) bash scripts/stress.sh cli' ]
}

@test "the replay carries KUBETAIL_REQUIRE_SANDBOX when set" {
  KUBETAIL_REQUIRE_SANDBOX=1 run bash "$tree/scripts/stress.sh" desktop-sidecar
  [ "$status" -eq 0 ]
  [ "${lines[0]}" = "CPU=4 COUNT=3 RACE=true STRESS_ID=cli-ubuntu-24.04-race-cpu4 KUBETAIL_REQUIRE_SANDBOX=1 bash scripts/stress.sh desktop-sidecar" ]
}

@test "the report's commands for the sidecar set SSH_AUTH_SOCK empty" {
  run bash "$tree/scripts/stress.sh" desktop-sidecar
  [ "$status" -eq 0 ]
  grep -q -- "go run ./scripts/stress.go .* -env SSH_AUTH_SOCK= stress/stress.json" "$GO_LOG"
}

@test "the report's commands carry KUBETAIL_REQUIRE_SANDBOX when set, quoted" {
  KUBETAIL_REQUIRE_SANDBOX='1 x' run bash "$tree/scripts/stress.sh" desktop-sidecar
  [ "$status" -eq 0 ]
  grep -qF -- '-env SSH_AUTH_SOCK= KUBETAIL_REQUIRE_SANDBOX=1\ x stress/stress.json' "$GO_LOG"
}

@test "a CPU that is not a positive number with no leading zero fails before any test runs" {
  for cpu in 1,4 08 010 0; do
    CPU=$cpu run bash "$tree/scripts/stress.sh" cli
    [ "$status" -eq 2 ]
    [ ! -e "$GO_LOG" ]
  done
  [[ "$output" == *"CPU must be a positive number"* ]]
}

@test "a COUNT that is not a positive number fails before any test runs" {
  for count in 0 03 1,2 x; do
    COUNT=$count run bash "$tree/scripts/stress.sh" cli
    [ "$status" -eq 2 ]
    [[ "$output" == *"COUNT must be a positive number with no leading zero, not $count"* ]]
    [ ! -e "$GO_LOG" ]
  done
}

@test "a RACE other than true or false fails before any test runs" {
  for race in TRUE 1 yes; do
    RACE=$race run bash "$tree/scripts/stress.sh" cli
    [ "$status" -eq 2 ]
    [[ "$output" == *"RACE must be true or false, not $race"* ]]
    [ ! -e "$GO_LOG" ]
  done
}
