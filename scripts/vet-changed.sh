#!/usr/bin/env bash
# Usage: vet-changed.sh cli|libs|cluster-api|cluster-agent|web|desktop[-Local Server|-host|-webview]
#
# Vets what the working tree's change reaches in one area, since the branch
# left main, for this platform and the default build tags: make vet-<area>
# without FULL=1. It prints each command it runs and each pass it skips. The
# local check before a push: it trades correctness for speed, and CI runs the
# full check.
#
#   cli, libs,     go vet and the go fix check on the changed Go packages and
#   cluster-api    every package of the area whose build or tests import one
#   cluster-agent  clippy, when cluster/agent/ or libs/proto/ changed
#   web            tsc -b, when a TypeScript file or its config changed
#   desktop        its Local Server, host and webview parts:
#   -Local Server       the Local Server as the Go areas
#   -host          the host's clippy, when its inputs changed
#   -webview       tsc -b, as web
#
# BASE is the ref the branch left, by default upstream/main or else origin/main.
# PNPM_INSTALLED=1, which make sets once install-web or install-desktop has
# run, skips the pnpm install before a TypeScript check.
set -euo pipefail
cd "$(dirname "$0")/.."

area=${1:-}
case "$area" in
  cli) mods=(cli dashboard) ;;
  libs) mods=(libs/go-common) ;;
  cluster-api) mods=(cluster/api) ;;
  cluster-agent | web | desktop | desktop-server | desktop-host | desktop-webview) ;;
  *)
    echo "usage: $0 cli|libs|cluster-api|cluster-agent|web|desktop[-server|-host|-webview]" >&2
    exit 2
    ;;
esac

# shellcheck source=scripts/lib/changed.sh
. scripts/lib/changed.sh

# run_diff <command>...: as run, failing when the command prints a diff.
run_diff() {
  local out
  echo "→ $*"
  out=$("$@" 2>&1) || true
  if [ -n "$out" ]; then
    echo "$out"
    echo "Run it without -diff and review the result."
    return 1
  fi
}

# As scripts/check-go-fix.sh runs go fix; keep the two in step.
fix_flags=(-plusbuild=false -stringsbuilder=false)

# tsc <app>: type-checks the app when its TypeScript or its dependencies
# changed, after pnpm install, as make vet-<area> FULL=1 does. tsc -b is
# incremental, so it checks the app whole.
tsc() {
  if has_code "^$1/.*\.tsx?$|^$1/(package\.json|pnpm-lock\.yaml|tsconfig[^/]*\.json)$"; then
    [ "${PNPM_INSTALLED:-}" = 1 ] || run pnpm -C "$1" install --frozen-lockfile
    run pnpm -C "$1" exec tsc -b
  else
    echo "Skipped tsc: no change to $1/'s TypeScript, tsconfigs, package.json or pnpm-lock.yaml."
  fi
}

desktop_server() {
  local server=local-server pkgs
  pkgs=$(go_scope "$server" | sed "s|^\./$server|.|")
  if [ -n "$pkgs" ]; then
    # shellcheck disable=SC2086 # one argument per package
    run go -C "$server" vet $pkgs
    # shellcheck disable=SC2086 # one argument per package
    run_diff go -C "$server" fix "${fix_flags[@]}" -diff $pkgs
  else
    echo "Skipped the server's go vet and go fix: no change reaches a package in $server."
  fi
  echo "Skipped the server's debug, livecache and liveswitch tags and check-server-deps.sh, which FULL=1 runs, staticcheck, which make staticcheck-desktop-server runs, and the other platforms, which CI runs."
}

desktop_host() {
  if desktop_host_reached; then
    # tauri-build fails without the bundled Local Server binary, which make
    # vet-desktop-host and test-desktop-host build first.
    run_in apps/desktop/src-tauri cargo clippy --all --all-targets -- -D warnings
  else
    echo "Skipped clippy: no change in apps/desktop/src-tauri/, local-server/proto/ or the layout fixture."
  fi
}

desktop_webview() { tsc apps/desktop; }

case "$area" in
  cli | libs | cluster-api)
    pkgs=$(go_scope "${mods[@]}")
    if [ -n "$pkgs" ]; then
      # shellcheck disable=SC2086 # one argument per package
      run go vet $pkgs
      # shellcheck disable=SC2086 # one argument per package
      run_diff go fix "${fix_flags[@]}" -diff $pkgs
    else
      echo "Skipped go vet and go fix: no change reaches a package in ${mods[*]}."
    fi
    echo "Skipped staticcheck, which make staticcheck-$area runs, and the other platforms, which CI runs."
    ;;
  cluster-agent)
    if has_code '^(cluster/agent|libs/proto)/'; then
      run_in cluster/agent cargo clippy --all --all-targets -- -D warnings
    else
      echo "Skipped clippy: no change in cluster/agent/ or libs/proto/."
    fi
    ;;
  web) tsc apps/web ;;
  desktop)
    desktop_server
    desktop_webview
    desktop_host
    ;;
  desktop-server) desktop_server ;;
  desktop-host) desktop_host ;;
  desktop-webview) desktop_webview ;;
esac
