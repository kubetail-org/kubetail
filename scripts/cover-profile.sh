#!/usr/bin/env bash
# Usage: cover-profile.sh <area> <out> [leg]
#
# Writes to <out> the coverage file the area's coverage job uploads to
# Codecov: a Go profile or a Rust LCOV file, each with its marked lines dropped
# (tools/coverignore), or Vitest's LCOV output. Each coverage-*.yml runs it.
#
#   cli, libs, cluster-api        the area's whole suite, each test binary
#                                 counting every package of the area
#   cluster-agent, desktop-host   cargo llvm-cov, which must be installed;
#                                 desktop-host builds the sidecar first
#                                 (scripts/build-desktop-sidecar.sh)
#   web, desktop-webview          vitest run, with coverage
#   desktop-sidecar               every package, built as the release is
#                                 (CGO_ENABLED=1 on macOS, 0 elsewhere), then
#                                 every package under -tags debug
#
# leg is the sidecar's alone, and names this host's GOOS: CI splits the
# sidecar's suite across one leg per OS. The linux leg runs the whole suite and
# the debug pass. The other legs run only the packages whose Go files differ
# from Linux's, listed at run time so a new split joins on its own, and no
# debug pass: no debug-tagged file is OS-specific.
#
# scripts/cover-changed.sh runs it under FULL=1, so a local run measures as CI
# does. PNPM_INSTALLED=1, which make sets once install-web or install-desktop
# has run, skips the pnpm install before vitest.
set -euo pipefail
cd "$(dirname "$0")/.."

usage() {
  echo "usage: $0 cli|libs|cluster-api|cluster-agent|web|desktop-sidecar|desktop-host|desktop-webview <out> [leg]" >&2
  exit 2
}
area=${1:-}
out=${2:-}
leg=${3:-}
[ -n "$out" ] || usage
if [ -n "$leg" ] && [ "$area" != desktop-sidecar ]; then
  echo "cover-profile.sh: a leg is desktop-sidecar's alone" >&2
  exit 2
fi
# Each tool runs in a directory of its own. A Windows path starts with its drive.
case "$out" in
  /* | [A-Za-z]:*) ;;
  *) out=$PWD/$out ;;
esac

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# go_profile <path>...: the Go area's whole suite.
go_profile() {
  local repo=github.com/kubetail-org/kubetail pkgs cover
  pkgs=$(printf './%s/... ' "$@")
  cover=$(printf "$repo/%s/...\n" "$@" | paste -sd, -)
  # shellcheck disable=SC2086 # one argument per package
  go test -timeout 20m -covermode=atomic -coverpkg="$cover" -coverprofile="$tmp/go.out" $pkgs
  (cd tools && go run ./coverignore -dir .. -o "$out" "$tmp/go.out")
}

# rust_profile <workspace>
rust_profile() {
  if ! (cd "$1" && cargo llvm-cov --version >/dev/null 2>&1); then
    echo "cargo-llvm-cov is not installed: cargo install cargo-llvm-cov --locked" >&2
    exit 1
  fi
  (cd "$1" && rustup component add llvm-tools-preview && cargo llvm-cov --lcov --output-path "$tmp/rust.lcov")
  (cd tools && go run ./coverignore -lcov -o "$out" "$tmp/rust.lcov")
}

# vitest_profile <app> <vitest flags>...
vitest_profile() {
  local app=$1
  shift
  [ "${PNPM_INSTALLED:-}" = 1 ] || pnpm -C "$app" install --frozen-lockfile
  pnpm -C "$app" exec vitest run "$@"
  # out may be Vitest's own file, which cp refuses to copy onto itself.
  [ "$app/coverage/lcov.info" -ef "$out" ] || cp "$app/coverage/lcov.info" "$out"
}

sidecar=apps/desktop/sidecar

# sidecar_test <go test arguments>...: the login shell's tests read
# SSH_AUTH_SOCK.
sidecar_test() {
  (cd "$sidecar" && SSH_AUTH_SOCK="" go test "$@")
}

sidecar_profile() {
  local pkgs=./... debug=1 profiles=("$tmp/untagged.out")
  local flags=(-timeout 30m -covermode=atomic -coverpkg=./...)
  # As scripts/build-sidecar.go builds it, with cgo on macOS alone, so the run
  # tests the files the release compiles, and a leg lists them.
  export CGO_ENABLED=0
  [ "$(go env GOOS)" != darwin ] || CGO_ENABLED=1
  if [ -n "$leg" ] && [ "$leg" != "$(go env GOOS)" ]; then
    echo "cover-profile.sh: leg $leg must be this host's GOOS, $(go env GOOS)" >&2
    exit 2
  fi
  if [ -n "$leg" ] && [ "$leg" != linux ]; then
    debug=
    # Test files too, since a package can split by OS in its tests alone.
    local files='{{.ImportPath}} {{.GoFiles}} {{.CgoFiles}} {{.TestGoFiles}} {{.XTestGoFiles}}' linux native
    linux=$(cd "$sidecar" && GOOS=linux go list -f "$files" ./... | sort)
    native=$(cd "$sidecar" && go list -f "$files" ./... | sort)
    pkgs=$(comm -13 <(echo "$linux") <(echo "$native") | cut -d' ' -f1)
    if [ -z "$pkgs" ]; then
      echo "no sidecar package splits by OS on $leg" >&2
      exit 1
    fi
    echo "Packages split by OS:"
    echo "$pkgs"
  fi
  # shellcheck disable=SC2086 # one import path per word
  sidecar_test "${flags[@]}" -coverprofile="$tmp/untagged.out" $pkgs
  if [ -n "$debug" ]; then
    # -tags debug compiles the environment overrides, which no other build has.
    sidecar_test -tags debug "${flags[@]}" -coverprofile="$tmp/debug.out" ./...
    profiles+=("$tmp/debug.out")
  fi
  (cd tools && go run ./coverignore -dir "../$sidecar" -o "$out" "${profiles[@]}")
}

case "$area" in
  cli) go_profile cli dashboard ;;
  libs) go_profile libs/go-common ;;
  cluster-api) go_profile cluster/api ;;
  cluster-agent) rust_profile cluster/agent ;;
  web) vitest_profile apps/web --coverage ;;
  desktop-sidecar) sidecar_profile ;;
  desktop-host)
    bash scripts/build-desktop-sidecar.sh always
    rust_profile apps/desktop/src-tauri
    ;;
  # --mode coverage measures the source without the React compiler.
  desktop-webview) vitest_profile apps/desktop --mode coverage ;;
  *) usage ;;
esac
