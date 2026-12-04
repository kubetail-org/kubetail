#!/usr/bin/env bash
# Usage: test-changed.sh cli|libs|cluster-api|cluster-agent|web|desktop[-sidecar|-host|-webview]|repo
#
# Runs the tests of one area that the working tree's change reaches, since the
# branch left main, with the flags make test-<area> FULL=1 uses: make
# test-<area> without FULL=1. It prints each command it runs and each suite it
# skips. The local check before a push: it trades correctness for speed, and
# CI runs the full check.
#
#   cli, libs,     the changed Go packages and every package of the area
#   cluster-api    whose build or tests import one (go_scope)
#   cluster-agent  cargo test, when cluster/agent/ or libs/proto/ changed
#   web            the tests vitest relates to the changed files in src/ and
#                  lint/, or the whole suite when the toolchain changed
#   desktop        its sidecar, host and webview parts:
#   -sidecar       the sidecar as the Go areas
#   -host          the host's cargo test, when its inputs changed
#   -webview       vitest, as web
#   repo           the bats files of the changed scripts (bats_scope), naming
#                  the ones it skips; make test-tools runs scripts/stress.go's
#                  test
#
# BASE is the ref the branch left, by default upstream/main or else origin/main.
# PNPM_INSTALLED=1, which make sets once install-web or install-desktop has
# run, skips the pnpm install before vitest.
set -euo pipefail
cd "$(dirname "$0")/.."

area=${1:-}
case "$area" in
  cli) mods=(cli dashboard) ;;
  libs) mods=(libs/go-common) ;;
  cluster-api) mods=(cluster/api) ;;
  cluster-agent | web | desktop | desktop-sidecar | desktop-host | desktop-webview | repo) ;;
  *)
    echo "usage: $0 cli|libs|cluster-api|cluster-agent|web|desktop[-sidecar|-host|-webview]|repo" >&2
    exit 2
    ;;
esac

# shellcheck source=scripts/lib/changed.sh
. scripts/lib/changed.sh

# vitest <app>: runs vitest on the tests the app's change reaches, after pnpm
# install, as make test-<area> FULL=1 does.
vitest() {
  local scope
  scope=$(vitest_scope "$1")
  if [ -n "$scope" ]; then
    [ "${PNPM_INSTALLED:-}" = 1 ] || run pnpm -C "$1" install --frozen-lockfile
    # shellcheck disable=SC2086 # one argument per word
    run pnpm -C "$1" exec vitest $scope
  else
    echo "Skipped vitest: no change in $1/src/, $1/lint/ or its toolchain."
  fi
}

desktop_sidecar() {
  local sidecar=apps/desktop/sidecar pkgs
  pkgs=$(go_scope "$sidecar" | sed "s|^\./$sidecar|.|")
  if [ -n "$pkgs" ]; then
    # As make test-desktop-sidecar FULL=1 runs them.
    # shellcheck disable=SC2086 # one argument per package
    run env GORACE=atexit_sleep_ms=0 SSH_AUTH_SOCK= go -C "$sidecar" test -race -short -gcflags='modernc.org/...=-d=checkptr=0' -gcflags='modernc.org/sqlite/lib=-race=false' $pkgs
  else
    echo "Skipped the sidecar's go test: no change reaches a package in $sidecar."
  fi
}

desktop_host() {
  if desktop_host_reached; then
    # tauri-build fails without the bundled sidecar binary, which make
    # vet-desktop-host and test-desktop-host build first.
    run_in apps/desktop/src-tauri cargo test
  else
    echo "Skipped the host's cargo test: no change in apps/desktop/src-tauri/, apps/desktop/proto/ or the layout fixture."
  fi
}

desktop_webview() { vitest apps/desktop; }

case "$area" in
  cli | libs | cluster-api)
    pkgs=$(go_scope "${mods[@]}")
    if [ -n "$pkgs" ]; then
      # GORACE drops the race detector's one-second sleep as each test binary exits.
      # shellcheck disable=SC2086 # one argument per package
      run env GORACE=atexit_sleep_ms=0 go test -race $pkgs
    else
      echo "Skipped go test: no change reaches a package in ${mods[*]}."
    fi
    ;;
  cluster-agent)
    if has_code '^(cluster/agent|libs/proto)/'; then
      run_in cluster/agent cargo test
    else
      echo "Skipped cargo test: no change in cluster/agent/ or libs/proto/."
    fi
    ;;
  web) vitest apps/web ;;
  desktop)
    desktop_sidecar
    desktop_webview
    desktop_host
    ;;
  desktop-sidecar) desktop_sidecar ;;
  desktop-host) desktop_host ;;
  desktop-webview) desktop_webview ;;
  repo)
    files=$(bats_scope)
    if [ -n "$files" ]; then
      # shellcheck disable=SC2086 # one argument per file
      run bats $files
    else
      echo "Skipped bats: no changed script has a bats file."
    fi
    skipped=$(printf '%s\n' scripts/*.bats scripts/lib/*.bats apps/desktop/scripts/*.bats | existing | grep -vxF -e "$files" || true)
    if [ -n "$skipped" ]; then
      echo "Skipped the bats files no change reaches: ${skipped//$'\n'/ }"
    fi
    ;;
esac
