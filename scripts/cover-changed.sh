#!/usr/bin/env bash
# Usage: cover-changed.sh cli|libs|cluster-api|cluster-agent|web|local-server|desktop
#
# Lists the lines the working tree changes in one coverage area, since the
# branch left main, that a local coverage run measured and no test reached
# (tools/coverdiff). A pre-push aid, not the gate: each coverage-*.yml's Gate
# merges every OS's runs, so a line only another OS's tests reach is listed
# here.
#
#   cli            cli/ and dashboard/, each test binary counting both
#   libs           libs/go-common/
#   cluster-api    cluster/api/
#   cluster-agent  cluster/agent/ and libs/proto/, with cargo-llvm-cov
#   web            apps/web/, the tests vitest relates to the changed files in
#                  src/, or the whole suite when the toolchain changed
#   local-server   local-server/, as the Go areas, untagged
#   desktop        apps/desktop/: the webview as web, src/, lint/ and vite/; and
#                  the host's whole suite when its inputs changed, with
#                  cargo-llvm-cov
#
# A Go area runs the changed packages' tests, and -coverpkg names them alone,
# since only their lines are judged: a dashboard/ line only the CLI's tests
# reach is listed. FULL=1 runs every suite of the area through
# scripts/cover-profile.sh, as its coverage-*.yml does, the Local Server's -tags
# debug run included, even when no line changed. The Rust suites run whole
# through it every time. A scoped run measures its packages with
# cover-profile.sh's flags; keep the two in step.
#
# BASE is the ref the branch left, by default upstream/main or else
# origin/main. PNPM_INSTALLED=1, which make sets once install-web or
# install-desktop has run, skips the pnpm install before vitest, here and in
# cover-profile.sh.
set -euo pipefail
cd "$(dirname "$0")/.."

area=${1:-}
case "$area" in
  cli) paths=(cli dashboard) ;;
  libs) paths=(libs/go-common) ;;
  cluster-api) paths=(cluster/api) ;;
  cluster-agent) paths=(cluster/agent libs/proto) ;;
  web) paths=(apps/web) ;;
  local-server) paths=(local-server) ;;
  desktop) paths=(apps/desktop) ;;
  *)
    echo "usage: $0 cli|libs|cluster-api|cluster-agent|web|local-server|desktop" >&2
    exit 2
    ;;
esac

full=${FULL:-}
if [ "$full" = 1 ]; then
  echo "note: CI measures the whole area; before a push, run make cover-$area without FULL=1"
fi

# shellcheck source=scripts/lib/changed.sh
. scripts/lib/changed.sh

out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT

# The paths .github/codecov.yml ignores, which the gate never judges. Keep the
# two lists in step.
ignored=(
  'dashboard/graph/generated.go'
  'dashboard/graph/model/models_gen.go'
  'cluster/api/graph/generated.go'
  'cluster/api/graph/model/models_gen.go'
  'libs/go-common/clusteragentpb/**'
  'libs/go-common/testpb/**'
  'apps/web/src/lib/graphql/*/__generated__/**'
  'dashboard/**/mock/**'
  'libs/go-common/**/mock/**'
  'libs/go-common/testutils/**'
  'apps/web/src/mocks/**'
  'apps/web/src/test-utils.tsx'
  'local-server/graph/generated.go'
  'local-server/graph/model/models_gen.go'
  'local-server/grpc/authpb/**'
  'local-server/grpc/pokepb/**'
  'local-server/grpc/notificationpb/**'
  'local-server/scripts/**'
  'apps/desktop/src/gql/**'
  'apps/desktop/src/routeTree.ts'
  'apps/desktop/src/main.tsx'
  'apps/desktop/src/test-utils.tsx'
  'apps/desktop/src-tauri/src/main.rs'
  'apps/desktop/src-tauri/src/app_menu/macos.rs'
  'apps/desktop/src-tauri/src/dock_menu/macos.rs'
  'apps/desktop/src-tauri/src/os_notifications/macos.rs'
  'apps/desktop/src-tauri/src/tray/macos.rs'
  'apps/desktop/src-tauri/src/wake/linux.rs'
  'apps/desktop/src-tauri/src/wake/windows.rs'
  'apps/desktop/src-tauri/src/updater/platform.rs'
  'apps/desktop/src-tauri/src/updater/linux.rs'
  'apps/desktop/src-tauri/examples/check_update_manifest.rs'
  'apps/desktop/src-tauri/examples/verify_update_envelope.rs'
)
measured=("${paths[@]}")
for p in "${ignored[@]}"; do measured+=(":(exclude,glob)$p"); done

# The area's changed lines: tracked changes against the merge base, then each
# untracked file whole. --no-index exits 1 when the files differ.
diff_opts=(-U0 --no-color --no-ext-diff --src-prefix=a/ --dst-prefix=b/)
{
  git diff "${diff_opts[@]}" "$merge_base" -- "${measured[@]}"
  git ls-files --others --exclude-standard -- "${measured[@]}" | while read -r f; do
    git diff "${diff_opts[@]}" --no-index /dev/null "$f" || true
  done
} >"$out/changes.diff"

if [ ! -s "$out/changes.diff" ] && [ "$full" != 1 ]; then
  echo "No change in ${paths[*]}; nothing to check."
  exit 0
fi

reports=()
repo=github.com/kubetail-org/kubetail

# profile <area> <out>: the area's whole suite, as its coverage job measures it.
profile() {
  run bash scripts/cover-profile.sh "$1" "$2"
}

case "$area" in
  cli | libs | cluster-api)
    if [ "$full" = 1 ]; then
      profile "$area" "$out/go.out"
      reports+=(-go ".=$out/go.out")
    else
      pattern=$(IFS='|' && echo "${paths[*]}")
      pkgs=$(grep -E "^\./($pattern)(/|$)" <<<"$(go_pkgs)" || true)
      cover=$(paste -sd, - <<<"${pkgs//.\//$repo/}")
      if [ -n "$pkgs" ]; then
        # shellcheck disable=SC2086 # one argument per package
        go test -covermode=atomic -coverpkg="$cover" -coverprofile="$out/go.out" $pkgs
        (cd tools && go run ./coverignore -dir .. -o "$out/go-filtered.out" "$out/go.out")
        reports+=(-go ".=$out/go-filtered.out")
      fi
    fi
    ;;
  cluster-agent)
    profile cluster-agent "$out/rust.lcov"
    reports+=(-lcov "$out/rust.lcov")
    ;;
  web)
    if [ "$full" = 1 ]; then
      profile web "$out/web.lcov"
      reports+=(-lcov "$out/web.lcov")
    else
      vitest=$(vitest_scope apps/web)
      if [ -n "$vitest" ]; then
        [ "${PNPM_INSTALLED:-}" = 1 ] || pnpm -C apps/web install --frozen-lockfile
        # shellcheck disable=SC2086 # one argument per word
        pnpm -C apps/web exec vitest $vitest --coverage
        reports+=(-lcov "$PWD/apps/web/coverage/lcov.info")
      fi
    fi
    ;;
  local-server)
    server=local-server
    if [ "$full" = 1 ]; then
      profile local-server "$out/server.out"
      reports+=(-go "$server=$out/server.out")
    else
      pkgs=$(go_dirs "$server")
      if [ -n "$pkgs" ]; then
        # The login shell's tests read SSH_AUTH_SOCK, as in CI's run. cgo as
        # the release builds it: on macOS alone.
        cgo=0
        [ "$(go env GOOS)" != darwin ] || cgo=1
        # shellcheck disable=SC2086 # one argument per package
        CGO_ENABLED=$cgo SSH_AUTH_SOCK="" go -C "$server" test -covermode=atomic -coverpkg=./... -coverprofile="$out/server.out" $pkgs
        (cd tools && go run ./coverignore -dir "../$server" -o "$out/server-filtered.out" "$out/server.out")
        reports+=(-go "$server=$out/server-filtered.out")
      fi
    fi
    ;;
  desktop)
    if [ "$full" = 1 ]; then
      profile desktop-webview "$out/webview.lcov"
      reports+=(-lcov "$out/webview.lcov")
    else
      vitest=$(vitest_scope apps/desktop)
      if [ -n "$vitest" ]; then
        [ "${PNPM_INSTALLED:-}" = 1 ] || pnpm -C apps/desktop install --frozen-lockfile
        # --mode coverage measures the source without the React compiler.
        # shellcheck disable=SC2086 # one argument per word
        pnpm -C apps/desktop exec vitest $vitest --mode coverage
        reports+=(-lcov "$PWD/apps/desktop/coverage/lcov.info")
      fi
    fi
    # cover-profile.sh builds the Local Server first, which tauri-build needs.
    if [ "$full" = 1 ] || desktop_host_reached; then
      profile desktop-host "$out/host.lcov"
      reports+=(-lcov "$out/host.lcov")
    fi
    ;;
esac

if [ ${#reports[@]} -eq 0 ]; then
  echo "No changed file in ${paths[*]} has tests to run; nothing to check."
  exit 0
fi
if [ ! -s "$out/changes.diff" ]; then
  echo "Ran every suite in ${paths[*]}; no line changed, so nothing to check."
  exit 0
fi
(cd tools && go run ./coverdiff -root .. -diff "$out/changes.diff" "${reports[@]}")
echo "Every changed line a test measured is covered."
