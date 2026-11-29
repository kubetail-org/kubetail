#!/usr/bin/env bash
# Usage: go-test.sh <module>...
#        go-test.sh apps/desktop/sidecar
#
# Builds, then tests, Go modules given as paths from the repo root: make
# test-<area> FULL=1 runs it. The race detector is missing on 386, 32-bit arm
# and windows/arm64, where the race pass is skipped. The flags are CI's, byte
# for byte, so main's cached results replay on a PR.
#
#   <module>...           go build, which links each main package, then
#                         discards it, then go test, then go test -race
#   apps/desktop/sidecar  in the sidecar's module, outside go.work: go build,
#                         then the race pass, or the plain one where the
#                         platform has no race detector. Its first line is the
#                         command that replays the run, with
#                         KUBETAIL_REQUIRE_SANDBOX and KUBETAIL_TEST_AZ when
#                         set: the first fails the sandbox's tests rather than
#                         skipping them, the second names the az the Azure
#                         tests run.
#
# The sidecar's race pass: checkptr, which -race turns on, is off for
# modernc's packages, where it spends a quarter of agent/chat's CPU. modernc's
# transpiled SQLite (sqlite/lib) is also left out of the race instrumentation,
# which runs every memory access it makes through ThreadSanitizer. The later
# -gcflags pattern wins for it, and without -race checkptr is off too. libc
# stays instrumented: without it, the detector loses happens-before edges and
# reports false races. stress-desktop.yml instruments everything. The login
# shell's tests read SSH_AUTH_SOCK. GORACE drops the race detector's
# one-second sleep at each clean exit. -short: a sweep a test shrinks under it
# runs whole in stress-desktop.yml.
set -euo pipefail
cd "$(dirname "$0")/.."

usage() {
  echo "usage: $0 <module>... | apps/desktop/sidecar" >&2
  exit 2
}
[ $# -gt 0 ] || usage

# run <command>...: prints the command, then runs it.
run() {
  echo "$*"
  "$@"
}

platform="$(go env GOOS)/$(go env GOARCH)"
race=true
case "$platform" in
  */386 | */arm | windows/arm64) race=false ;;
esac
skipped="Skipped go test -race: $platform has no race detector."

sidecar=apps/desktop/sidecar
if [ "$1" = "$sidecar" ]; then
  [ $# -eq 1 ] || usage
  # Each value is quoted, so none is read as code: a dispatch input sets some.
  vars=""
  for v in KUBETAIL_REQUIRE_SANDBOX KUBETAIL_TEST_AZ; do
    if [ -n "${!v:-}" ]; then
      vars+="$v=$(printf %q "${!v}") "
    fi
  done
  echo "${vars}bash scripts/go-test.sh $sidecar"
  cd "$sidecar"
  run go build ./...
  if [ "$race" = true ]; then
    echo "GORACE=atexit_sleep_ms=0 SSH_AUTH_SOCK= go test -race -short -gcflags='modernc.org/...=-d=checkptr=0' -gcflags='modernc.org/sqlite/lib=-race=false' ./..."
    GORACE=atexit_sleep_ms=0 SSH_AUTH_SOCK='' go test -race -short \
      -gcflags='modernc.org/...=-d=checkptr=0' \
      -gcflags='modernc.org/sqlite/lib=-race=false' ./...
  else
    echo "$skipped"
    run go test ./...
  fi
  exit
fi

pkgs=()
for m in "$@"; do
  [ "$m" != "$sidecar" ] || usage
  pkgs+=("./$m/...")
done
run go build "${pkgs[@]}"
run go test "${pkgs[@]}"
if [ "$race" = true ]; then
  run go test -race "${pkgs[@]}"
else
  echo "$skipped"
fi
