#!/usr/bin/env bats

# stress.sh runs from a copy in a temporary tree, so its stress/ lands there,
# with go and jq stubbed: go logs each call with its directory and
# SSH_AUTH_SOCK, its test exits with $GO_TEST_STATUS and stress.go's -check
# with $GO_CHECK_STATUS.
setup() {
  tree="$BATS_TEST_TMPDIR/tree"
  bin="$BATS_TEST_TMPDIR/bin"
  mkdir -p "$tree/scripts" "$bin"
  cp "$BATS_TEST_DIRNAME/stress.sh" "$tree/scripts/"
  export GO_LOG="$BATS_TEST_TMPDIR/go.log" GO_TEST_STATUS=0 GO_CHECK_STATUS=0
  cat >"$bin/go" <<'EOF'
#!/bin/sh
echo "go $* (in ${PWD##*/tree}, SSH_AUTH_SOCK=${SSH_AUTH_SOCK-unset})" >>"$GO_LOG"
case "$*" in
*" -check "*) exit "$GO_CHECK_STATUS" ;;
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
  unset KUBETAIL_REQUIRE_SANDBOX KUBETAIL_SEED_FACTOR PKG RUN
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

@test "the server runs in its module with SSH_AUTH_SOCK empty" {
  run bash "$tree/scripts/stress.sh" local-server
  [ "$status" -eq 0 ]
  grep -q -- "go -C local-server test -race .* ./... (in , SSH_AUTH_SOCK=)" "$GO_LOG"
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
  KUBETAIL_REQUIRE_SANDBOX=1 run bash "$tree/scripts/stress.sh" local-server
  [ "$status" -eq 0 ]
  [ "${lines[0]}" = "CPU=4 COUNT=3 RACE=true STRESS_ID=cli-ubuntu-24.04-race-cpu4 KUBETAIL_REQUIRE_SANDBOX=1 bash scripts/stress.sh local-server" ]
}

@test "the report's commands for the server set SSH_AUTH_SOCK empty" {
  run bash "$tree/scripts/stress.sh" local-server
  [ "$status" -eq 0 ]
  grep -q -- "go run ./scripts/stress.go .* -env SSH_AUTH_SOCK= stress/stress.json" "$GO_LOG"
}

@test "the report's commands carry KUBETAIL_REQUIRE_SANDBOX when set, quoted" {
  KUBETAIL_REQUIRE_SANDBOX='1 x' run bash "$tree/scripts/stress.sh" local-server
  [ "$status" -eq 0 ]
  grep -qF -- '-env SSH_AUTH_SOCK= KUBETAIL_REQUIRE_SANDBOX=1\ x stress/stress.json' "$GO_LOG"
}

@test "PKG names the packages to run in the area's module, and the replay carries it" {
  PKG='./internal/services/logs ./internal/services/logs/logsync' run bash "$tree/scripts/stress.sh" local-server
  [ "$status" -eq 0 ]
  grep -q -- "go -C local-server test -race .* -json ./internal/services/logs ./internal/services/logs/logsync (in " "$GO_LOG"
  [ "${lines[0]}" = 'CPU=4 COUNT=3 RACE=true STRESS_ID=cli-ubuntu-24.04-race-cpu4 PKG=./internal/services/logs\ ./internal/services/logs/logsync bash scripts/stress.sh local-server' ]
}

@test "the replay and the report's commands carry KUBETAIL_SEED_FACTOR when set" {
  KUBETAIL_SEED_FACTOR=10 run bash "$tree/scripts/stress.sh" local-server
  [ "$status" -eq 0 ]
  [ "${lines[0]}" = "CPU=4 COUNT=3 RACE=true STRESS_ID=cli-ubuntu-24.04-race-cpu4 KUBETAIL_SEED_FACTOR=10 bash scripts/stress.sh local-server" ]
  grep -qF -- '-env SSH_AUTH_SOCK= KUBETAIL_SEED_FACTOR=10 stress/stress.json' "$GO_LOG"
}

@test "RUN picks the tests to run, and the replay and the report's commands carry it" {
  RUN='^TestSeeded|Fuzz$' run bash "$tree/scripts/stress.sh" local-server
  [ "$status" -eq 0 ]
  grep -qF -- "go -C local-server test -race -cpu 4 -shuffle=on -count=3 -run ^TestSeeded|Fuzz$ -timeout 90m -json ./... (in " "$GO_LOG"
  grep -qF -- 'go run ./scripts/stress.go -check -run ^TestSeeded|Fuzz$ (in ' "$GO_LOG"
  grep -qF -- '-race=true -run ^TestSeeded|Fuzz$ -runner ' "$GO_LOG"
  [ "${lines[0]}" = 'CPU=4 COUNT=3 RACE=true STRESS_ID=cli-ubuntu-24.04-race-cpu4 RUN=\^TestSeeded\|Fuzz\$ bash scripts/stress.sh local-server' ]
}

@test "a RUN with a space runs, as go test reads a space as _" {
  RUN='^TestA$/^hello world$' run bash "$tree/scripts/stress.sh" local-server
  [ "$status" -eq 0 ]
  grep -qF -- "-count=3 -run ^TestA$/^hello world$ -timeout 90m " "$GO_LOG"
}

@test "a RUN stress.go's check rejects fails before any test runs" {
  GO_CHECK_STATUS=2 RUN='^Test[' run bash "$tree/scripts/stress.sh" local-server
  [ "$status" -eq 2 ]
  [ "$(wc -l <"$GO_LOG")" -eq 1 ]
  grep -qF -- 'go run ./scripts/stress.go -check -run ^Test[ (in ' "$GO_LOG"
}

@test "no RUN runs no check" {
  run bash "$tree/scripts/stress.sh" cli
  [ "$status" -eq 0 ]
  run grep -q -- '-check' "$GO_LOG"
  [ "$status" -eq 1 ]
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

@test "a KUBETAIL_SEED_FACTOR that is not a positive number fails before any test runs" {
  for factor in 0 010 1.5 x; do
    KUBETAIL_SEED_FACTOR=$factor run bash "$tree/scripts/stress.sh" local-server
    [ "$status" -eq 2 ]
    [[ "$output" == *"KUBETAIL_SEED_FACTOR must be a positive number with no leading zero, not $factor"* ]]
    [ ! -e "$GO_LOG" ]
  done
}

@test "a KUBETAIL_SEED_FACTOR past 1000 fails before any test runs" {
  for factor in 1001 99999 9223372036854775808; do
    KUBETAIL_SEED_FACTOR=$factor run bash "$tree/scripts/stress.sh" local-server
    [ "$status" -eq 2 ]
    [[ "$output" == *"KUBETAIL_SEED_FACTOR must be at most 1000, not $factor"* ]]
    [ ! -e "$GO_LOG" ]
  done
}

@test "PKG on several lines runs every package it names" {
  PKG=$'./internal/services/logs\n./internal/services/logs/logsync' run bash "$tree/scripts/stress.sh" local-server
  [ "$status" -eq 0 ]
  grep -q -- "go -C local-server test -race .* -json ./internal/services/logs ./internal/services/logs/logsync (in " "$GO_LOG"
}

@test "a PKG of whitespace alone fails before any test runs" {
  PKG=$' \n\t' run bash "$tree/scripts/stress.sh" local-server
  [ "$status" -eq 2 ]
  [[ "$output" == *"PKG must name at least one package"* ]]
  [ ! -e "$GO_LOG" ]
}

@test "a PKG pattern on a later line that is not a ./ path fails before any test runs" {
  PKG=$'./internal/a\n-exec=/bin/sh' run bash "$tree/scripts/stress.sh" local-server
  [ "$status" -eq 2 ]
  [[ "$output" == *"PKG must name packages as ./ patterns, not -exec=/bin/sh"* ]]
  [ ! -e "$GO_LOG" ]
}

@test "a PKG pattern that is not a ./ path fails before any test runs" {
  for pkg in -exec=/bin/sh './internal/a -run=X' example.com/a; do
    PKG=$pkg run bash "$tree/scripts/stress.sh" local-server
    [ "$status" -eq 2 ]
    [[ "$output" == *"PKG must name packages as ./ patterns, not "* ]]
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
