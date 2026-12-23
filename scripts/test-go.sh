#!/usr/bin/env bash
# Usage: test-go.sh <module>...
#        test-go.sh local-server
#
# Builds, then tests, Go modules given as paths from the repo root: make
# test-<area> FULL=1 runs it. The race detector is missing on 386, 32-bit arm
# and windows/arm64, where the race pass is skipped. The flags are CI's, byte
# for byte, so main's cached results replay on a PR.
#
#   <module>...           go build, which links each main package, then
#                         discards it, then go test, then go test -race
#   local-server          in Local-Server's module, outside go.work:
#                         go build, then the race pass, or the plain one where
#                         the platform has no race detector. Its first line is
#                         the command that replays the run, with
#                         KUBETAIL_REQUIRE_SANDBOX and KUBETAIL_TEST_AZ when
#                         set: the first fails the sandbox's tests rather than
#                         skipping them, the second names the az the Azure
#                         tests run.
#
# RUN=<regexp> and PKG=<package pattern>, either alone or both, run the race pass
# alone, with its flags, on the tests RUN names in the packages PKG names: by
# default every test, in every package of the modules. Separate several patterns
# with spaces. PKG is relative to local-server/ for Local-Server, whose module is
# outside go.work, and to the repo root for the others:
#
#   PKG=./internal/services/logs RUN='^TestPages' test-go.sh local-server
#   PKG=./cli/cmd test-go.sh cli dashboard
#
# Local-Server's race pass: checkptr, which -race turns on, is off for
# modernc's packages, where it spends a quarter of agent/chat's CPU. modernc's
# transpiled SQLite (sqlite/lib) is also left out of the race instrumentation,
# which runs every memory access it makes through ThreadSanitizer. The later
# -gcflags pattern wins for it, and without -race checkptr is off too. libc
# stays instrumented: without it, the detector loses happens-before edges and
# reports false races. stress-local-server.yml instruments everything. The login
# shell's tests read SSH_AUTH_SOCK. GORACE drops the race detector's
# one-second sleep at each clean exit. -short: a sweep a test shrinks under it
# runs whole in stress-local-server.yml.
set -euo pipefail
cd "$(dirname "$0")/.."

usage() {
  echo "usage: $0 <module>... | local-server" >&2
  exit 2
}
[ $# -gt 0 ] || usage

# quoted <word>...: the words as a shell reads them back.
quoted() {
  local line
  line=$(printf ' %q' "$@")
  echo "${line# }"
}

# run <command>...: prints the command, then runs it.
run() {
  quoted "$@"
  "$@"
}

# targeted <package>...: sets args to what go test takes for RUN and PKG, the given
# packages without PKG. It fails when neither is set.
targeted() {
  [ -n "${RUN:-}${PKG:-}" ] || return 1
  args=("$@")
  [ -z "${PKG:-}" ] || read -ra args <<<"$PKG"
  [ -z "${RUN:-}" ] || args=(-run "$RUN" "${args[@]}")
}

platform="$(go env GOOS)/$(go env GOARCH)"
race=true
case "$platform" in
  */386 | */arm | windows/arm64) race=false ;;
esac
skipped="Skipped go test -race: $platform has no race detector."

server=local-server
if [ "$1" = "$server" ]; then
  [ $# -eq 1 ] || usage
  # Each value is quoted, so none is read as code: a dispatch input sets some.
  vars=""
  for v in KUBETAIL_REQUIRE_SANDBOX KUBETAIL_TEST_AZ RUN PKG; do
    if [ -n "${!v:-}" ]; then
      vars+="$v=$(printf %q "${!v}") "
    fi
  done
  echo "${vars}bash scripts/test-go.sh $server"
  cd "$server"
  if ! targeted ./...; then
    args=(./...)
    run go build ./...
  fi
  if [ "$race" = true ]; then
    echo "GORACE=atexit_sleep_ms=0 SSH_AUTH_SOCK= go test -race -short -gcflags='modernc.org/...=-d=checkptr=0' -gcflags='modernc.org/sqlite/lib=-race=false' $(quoted "${args[@]}")"
    GORACE=atexit_sleep_ms=0 SSH_AUTH_SOCK='' go test -race -short \
      -gcflags='modernc.org/...=-d=checkptr=0' \
      -gcflags='modernc.org/sqlite/lib=-race=false' "${args[@]}"
  else
    echo "$skipped"
    run go test "${args[@]}"
  fi
  exit
fi

pkgs=()
for m in "$@"; do
  [ "$m" != "$server" ] || usage
  pkgs+=("./$m/...")
done
if targeted "${pkgs[@]}"; then
  if [ "$race" = true ]; then
    run go test -race "${args[@]}"
  else
    echo "$skipped"
    run go test "${args[@]}"
  fi
  exit
fi
run go build "${pkgs[@]}"
run go test "${pkgs[@]}"
if [ "$race" = true ]; then
  run go test -race "${pkgs[@]}"
else
  echo "$skipped"
fi
