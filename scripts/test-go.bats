#!/usr/bin/env bats

# go stubbed: it logs each call with its directory and the GORACE and
# SSH_AUTH_SOCK it runs under, and reports GOOS and GOARCH as $FAKE_GOOS and
# $FAKE_GOARCH.
setup() {
  bin="$BATS_TEST_TMPDIR/bin"
  mkdir -p "$bin"
  export GO_LOG="$BATS_TEST_TMPDIR/go.log" FAKE_GOOS=linux FAKE_GOARCH=amd64
  root=$(cd "$BATS_TEST_DIRNAME/.." && pwd)
  export root
  cat >"$bin/go" <<'EOF'
#!/bin/sh
if [ "$1" = env ]; then
  case "$2" in
  GOOS) echo "$FAKE_GOOS" ;;
  GOARCH) echo "$FAKE_GOARCH" ;;
  esac
  exit 0
fi
echo "go $* (in ${PWD#"$root"}, GORACE=${GORACE-unset}, SSH_AUTH_SOCK=${SSH_AUTH_SOCK-unset})" >>"$GO_LOG"
EOF
  chmod +x "$bin/go"
  PATH="$bin:$PATH"
  script="$BATS_TEST_DIRNAME/test-go.sh"
  export SSH_AUTH_SOCK=/agent.sock
  unset KUBETAIL_REQUIRE_SANDBOX KUBETAIL_TEST_AZ GORACE
}

@test "no module fails" {
  run bash "$script"
  [ "$status" -eq 2 ]
  [[ "$output" == *"usage:"* ]]
}

@test "the sidecar with another module fails" {
  run bash "$script" cli apps/desktop/sidecar
  [ "$status" -eq 2 ]
  run bash "$script" apps/desktop/sidecar cli
  [ "$status" -eq 2 ]
}

@test "modules build, then test without and with the race detector" {
  run bash "$script" cli dashboard
  [ "$status" -eq 0 ]
  diff "$GO_LOG" - <<'EOF'
go build ./cli/... ./dashboard/... (in , GORACE=unset, SSH_AUTH_SOCK=/agent.sock)
go test ./cli/... ./dashboard/... (in , GORACE=unset, SSH_AUTH_SOCK=/agent.sock)
go test -race ./cli/... ./dashboard/... (in , GORACE=unset, SSH_AUTH_SOCK=/agent.sock)
EOF
  [[ "$output" == *"go test -race ./cli/... ./dashboard/..."* ]]
}

@test "the race pass is skipped where the platform has no race detector" {
  for platform in linux/386 windows/386 linux/arm windows/arm64; do
    : >"$GO_LOG"
    FAKE_GOOS=${platform%/*} FAKE_GOARCH=${platform#*/} run bash "$script" libs/go-common
    [ "$status" -eq 0 ]
    [[ "$output" == *"Skipped go test -race: $platform has no race detector."* ]]
    diff "$GO_LOG" - <<'EOF'
go build ./libs/go-common/... (in , GORACE=unset, SSH_AUTH_SOCK=/agent.sock)
go test ./libs/go-common/... (in , GORACE=unset, SSH_AUTH_SOCK=/agent.sock)
EOF
  done
}

@test "the race pass runs on windows/amd64 and darwin/arm64" {
  for platform in windows/amd64 darwin/arm64; do
    : >"$GO_LOG"
    FAKE_GOOS=${platform%/*} FAKE_GOARCH=${platform#*/} run bash "$script" cluster/api
    [ "$status" -eq 0 ]
    grep -q -- "go test -race ./cluster/api/... " "$GO_LOG"
  done
}

@test "the sidecar builds, then runs the race pass in its module" {
  run bash "$script" apps/desktop/sidecar
  [ "$status" -eq 0 ]
  diff "$GO_LOG" - <<'EOF'
go build ./... (in /apps/desktop/sidecar, GORACE=unset, SSH_AUTH_SOCK=/agent.sock)
go test -race -short -gcflags=modernc.org/...=-d=checkptr=0 -gcflags=modernc.org/sqlite/lib=-race=false ./... (in /apps/desktop/sidecar, GORACE=atexit_sleep_ms=0, SSH_AUTH_SOCK=)
EOF
}

@test "the sidecar runs the plain pass where the platform has no race detector" {
  FAKE_GOOS=windows FAKE_GOARCH=arm64 run bash "$script" apps/desktop/sidecar
  [ "$status" -eq 0 ]
  [[ "$output" == *"Skipped go test -race: windows/arm64 has no race detector."* ]]
  diff "$GO_LOG" - <<'EOF'
go build ./... (in /apps/desktop/sidecar, GORACE=unset, SSH_AUTH_SOCK=/agent.sock)
go test ./... (in /apps/desktop/sidecar, GORACE=unset, SSH_AUTH_SOCK=/agent.sock)
EOF
}

@test "the sidecar's first line replays the run" {
  run bash "$script" apps/desktop/sidecar
  [ "${lines[0]}" = "bash scripts/test-go.sh apps/desktop/sidecar" ]
}

@test "the sidecar's replay carries each variable that is set, quoted" {
  KUBETAIL_REQUIRE_SANDBOX=1 KUBETAIL_TEST_AZ='/opt/az $(id)' run bash "$script" apps/desktop/sidecar
  [ "${lines[0]}" = 'KUBETAIL_REQUIRE_SANDBOX=1 KUBETAIL_TEST_AZ=/opt/az\ \$\(id\) bash scripts/test-go.sh apps/desktop/sidecar' ]
  KUBETAIL_TEST_AZ=/opt/az run bash "$script" apps/desktop/sidecar
  [ "${lines[0]}" = "KUBETAIL_TEST_AZ=/opt/az bash scripts/test-go.sh apps/desktop/sidecar" ]
}
