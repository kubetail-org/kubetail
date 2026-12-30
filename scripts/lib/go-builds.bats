#!/usr/bin/env bats

# go stubbed to report darwin as the host's GOOS.
setup() {
  real_go=$(command -v go || true)
  bin="$BATS_TEST_TMPDIR/bin"
  mkdir -p "$bin"
  printf '#!/bin/sh\necho darwin\n' >"$bin/go"
  chmod +x "$bin/go"
  PATH="$bin:$PATH"
  . "$(dirname "$BATS_TEST_FILENAME")/go-builds.sh"
}

# gofile <path> <package> [build constraint] writes a Go file to the fixture
# module.
gofile() {
  mkdir -p "$(dirname "$mod/$1")"
  {
    [ -z "${3:-}" ] || printf '//go:build %s\n\n' "$3"
    printf 'package %s\n' "$2"
  } >"$mod/$1"
}

@test "go_builds lists every platform by default" {
  run go_builds cli
  [ "$output" = $'linux - - ./...\nwindows - - ./...' ]
}

@test "go_builds with GO_BUILDS=host lists a workspace module once for this platform" {
  GO_BUILDS=host run go_builds cli
  [ "$output" = "darwin - - ./..." ]
}

@test "go_builds checks the server whole on linux/amd64 and each other platform where it differs" {
  tagged_packages() { :; }
  platform_packages() { [ "$2/$3" = linux/arm64 ] || printf '%s\n' "example.com/$2" example.com/c; }
  run go_builds local-server
  [ "$status" -eq 0 ]
  [ "$output" = "$(printf '%s\n' 'linux amd64 - ./...' 'darwin arm64 - example.com/darwin example.com/c' \
    'windows amd64 - example.com/windows example.com/c' 'linux - livecache,liveswitch ./internal/agent/catalog' \
    'linux - measure ./internal/services/logs')" ]
}

@test "go_builds with GO_BUILDS=host keeps each set of the server's tags" {
  tagged_packages() { printf '%s\n' example.com/a example.com/b; }
  platform_packages() { echo example.com/c; }
  GO_BUILDS=host run go_builds local-server
  [ "$output" = "$(printf 'darwin - %s\n' '- ./...' 'debug example.com/a example.com/b' 'livecache,liveswitch ./internal/agent/catalog' 'measure ./internal/services/logs')" ]
}

@test "go_builds fails when the server's packages cannot be listed" {
  tagged_packages() { return 1; }
  run go_builds local-server
  [ "$status" -ne 0 ]
}

@test "go_builds fails when the server's packages on a platform cannot be listed" {
  tagged_packages() { :; }
  platform_packages() { return 1; }
  run go_builds local-server
  [ "$status" -ne 0 ]
}

@test "tagged_packages lists every package with a file the tag changes, tests included" {
  [ -n "$real_go" ] || skip "needs go"
  PATH="${PATH#"$bin:"}"
  mod="$BATS_TEST_TMPDIR/mod"
  mkdir -p "$mod"
  printf 'module example.com/m\n\ngo 1.21\n' >"$mod/go.mod"
  gofile m.go m
  gofile debug.go m debug
  gofile release.go m '!debug'
  gofile test/test.go test
  gofile test/debug_test.go test debug
  gofile xtest/xtest.go xtest
  gofile xtest/debug_test.go xtest_test debug
  gofile linux/linux.go linux
  gofile linux/debug_windows.go linux debug
  gofile release/release.go release '!debug'
  gofile plain/plain.go plain
  GOWORK=off run tagged_packages "$mod" linux debug
  [ "$status" -eq 0 ]
  [ "$output" = $'example.com/m\nexample.com/m/test\nexample.com/m/xtest' ]
}

@test "tagged_packages lists a package whose cgo files the tag changes on its GOOS" {
  [ -n "$real_go" ] || skip "needs go"
  PATH="${PATH#"$bin:"}"
  mod="$BATS_TEST_TMPDIR/mod"
  mkdir -p "$mod"
  printf 'module example.com/m\n\ngo 1.21\n' >"$mod/go.mod"
  gofile keyring/keyring.go keyring
  gofile keyring/native_darwin.go keyring '!debug'
  printf '\nimport "C"\n' >>"$mod/keyring/native_darwin.go"
  gofile plain/plain.go plain
  run env GOWORK=off GOOS=darwin CGO_ENABLED=1 go -C "$mod" list -f '{{.CgoFiles}}' ./keyring
  [ "$output" = "[native_darwin.go]" ]
  GOWORK=off CGO_ENABLED=1 run tagged_packages "$mod" darwin debug
  [ "$status" -eq 0 ]
  [ "$output" = example.com/m/keyring ]
  GOWORK=off CGO_ENABLED=1 run tagged_packages "$mod" linux debug
  [ "$output" = "" ]
}

@test "platform_packages lists every package whose files differ from linux/amd64's, tests included, and none it does not build" {
  [ -n "$real_go" ] || skip "needs go"
  PATH="${PATH#"$bin:"}"
  mod="$BATS_TEST_TMPDIR/mod"
  mkdir -p "$mod"
  printf 'module example.com/m\n\ngo 1.21\n' >"$mod/go.mod"
  gofile m.go m
  gofile m_windows.go m
  gofile test/test.go test
  gofile test/test_windows_test.go test
  gofile arch/arch.go arch
  gofile arch/arch_arm64.go arch
  gofile only/only_windows.go only
  gofile linuxonly/linuxonly_linux.go linuxonly
  gofile plain/plain.go plain
  GOWORK=off run platform_packages "$mod" windows amd64
  [ "$status" -eq 0 ]
  [ "$output" = $'example.com/m\nexample.com/m/only\nexample.com/m/test' ]
  GOWORK=off run platform_packages "$mod" linux arm64
  [ "$output" = example.com/m/arch ]
  GOWORK=off run platform_packages "$mod" linux amd64
  [ "$output" = "" ]
}

@test "go_builds gives the server's macOS debug build cgo" {
  platform_packages() { :; }
  tagged_packages() { [ "$2" != darwin ] || [ "${CGO_ENABLED:-}" = 1 ] && echo "example.com/$2"; }
  run go_builds local-server
  [[ "$output" == *$'\nlinux - debug example.com/linux\n'* ]]
  [[ "$output" == *$'\ndarwin arm64 debug example.com/darwin\n'* ]]
}
