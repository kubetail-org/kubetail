# shellcheck shell=bash
# Sourced by scripts/*-changed.sh and build-desktop-server.sh, from the repo
# root. Sets what the working tree changes since the branch left main:
# committed, staged, unstaged and untracked.
#
#   merge_base  the commit the branch left
#   untracked   the untracked files
#   changed     every changed path, one per line
#
# The functions below read them.
#
# BASE names the branch to diff against. It defaults to upstream/main when there
# is an upstream remote, since a fork's origin/main can lag, else origin/main.

base="${BASE:-}"
if [ -z "$base" ]; then
  if git rev-parse -q --verify upstream/main >/dev/null; then
    base=upstream/main
  else
    base=origin/main
  fi
fi
merge_base=$(git merge-base "$base" HEAD)

untracked=$(git ls-files --others --exclude-standard)
changed=$({
  git diff --name-only "$merge_base"
  echo "$untracked"
} | sort -u)

has() { grep -qE "$1" <<<"$changed"; }

# has_code <regex>: a changed file other than Markdown matches.
has_code() { awk -v re="$1" '$0 ~ re && !/\.md$/ { found = 1 } END { exit !found }' <<<"$changed"; }

# A deleted file has nothing to check, and vitest refuses a path that isn't there.
existing() { while read -r f; do [ -e "$f" ] && echo "$f"; done; }

# run <command>...: prints the command, then runs it.
run() {
  echo "→ $*"
  "$@"
}

# run_in <dir> <command>...: as run, in the directory.
run_in() {
  local dir=$1
  shift
  echo "→ cd $dir && $*"
  (cd "$dir" && "$@")
}

# The Go workspace's modules, as go.work lists them.
go_modules='^(cli|cluster/api|dashboard|libs/go-common)/'

# The workspace shares one build list, so a change to go.work or to any of its
# modules' go.mod or go.sum can move a dependency of every module in it.
go_workspace_deps="^go\.work(\.sum)?$|${go_modules}go\.(mod|sum)$"

# go_pkgs: the changed Go packages, as paths from the repo root. A go.mod or
# go.sum change alone names none: CI checks the packages a dependency reaches.
go_pkgs() {
  grep -E "$go_modules.*\.go$" <<<"$changed" | xargs -r -n1 dirname | sort -u | existing | sed 's|^|./|' || true
}

# go_dirs <module>: the changed Go packages of a module outside the workspace,
# as paths from the module's directory. A `go:build ignore` script, which only
# `go run` builds, is no package's file.
go_dirs() {
  grep -E "^$1/.*\.go$" <<<"$changed" |
    while read -r f; do sed '/^package /q' "$f" 2>/dev/null | grep -qx '//go:build ignore' || echo "$f"; done |
    xargs -r -n1 dirname | sort -u | existing | sed "s|^$1|.|" || true
}

# vitest_scope <app>: the vitest arguments, from the app's directory, that run
# the changed files' tests: `run`, the whole suite, when the toolchain changed,
# else `related` with the changed files in src/, lint/ and vite/, else nothing.
# `related` follows imports, but misses a test that reaches a file only through
# a computed dynamic import.
vitest_scope() {
  if has "^$1/(package\.json|pnpm-lock\.yaml|vite\.config\.ts|vitest\.setup\.ts|tsconfig[^/]*\.json)$"; then
    echo run
    return
  fi
  local ts
  ts=$(grep -E "^$1/(src/.*\.tsx?|lint/.*\.[jt]s|vite/.*\.ts)$" <<<"$changed" | existing | sed "s|^$1/||" | paste -sd ' ' - || true)
  [ -z "$ts" ] || echo "related --run --passWithNoTests $ts"
}

# go_pkg_dirs: the package directory of each changed file read from stdin. A
# file other than Go counts for the nearest directory above it that holds Go
# (testdata/, an embedded file).
go_pkg_dirs() {
  local f d
  while read -r f; do
    d=$(dirname "$f")
    if [[ "$f" != *.go ]]; then
      while [ "$d" != . ] && ! compgen -G "$d/*.go" >/dev/null; do d=$(dirname "$d"); done
    fi
    [ "$d" = . ] || echo "$d"
  done
}

# go_scope <module>...: the packages of the named modules that the change
# reaches, as paths from the repo root: each changed package and every package
# whose build or tests import one, from any module of their workspace. The
# modules are all of the root workspace, or one module outside it. A change to
# go_workspace_deps, or to the outside module's go.mod, go.sum or go.work,
# names each module whole (./cli/...). It runs go only when a file other than
# Markdown changed in their workspace, and then fails when go fails, so a
# broken toolchain or workspace is never read as a change that reaches nothing.
go_scope() {
  local repo=github.com/kubetail-org/kubetail workspace dep_files mods pkgs deps m patterns=()
  if [[ "$1/" =~ $go_modules ]]; then
    workspace=$go_modules
    dep_files=$go_workspace_deps
  else
    workspace="^$1/"
    dep_files="^$1/go\.(mod|sum|work|work\.sum)$"
  fi
  if has "$dep_files"; then
    printf './%s/...\n' "$@"
    return
  fi
  has_code "$workspace" || return 0
  mods=$(go -C "$1" list -m -f '{{.Path}}') || return 1
  mods=${mods//$repo\//}
  pkgs=$(grep -E "^($(paste -sd '|' - <<<"$mods"))/" <<<"$changed" | grep -vE '\.md$|/go\.(mod|sum)$' | go_pkg_dirs | sort -u || true)
  [ -n "$pkgs" ] || return 0
  # -test adds each package's test variants, p.test and `p [p.test]`, whose
  # Deps hold its tests' imports. ForTest names the package of a variant.
  for m in $mods; do patterns+=("$repo/$m/..."); done
  deps=$(go -C "$1" list -e -test -f '{{or .ForTest .ImportPath}} {{join .Deps " "}}' "${patterns[@]}") || return 1
  # pkgs reaches awk through ENVIRON: macOS's awk rejects a newline in a -v value.
  pkgs=$pkgs awk -v repo="$repo/" -v asked="$*" '
    BEGIN {
      split(ENVIRON["pkgs"], p, "\n")
      for (i in p) changed[repo p[i]] = 1
      n = split(asked, a, " ")
    }
    {
      pkg = $1
      sub(/\.test$/, "", pkg)
      hit = pkg in changed
      for (i = 2; i <= NF && !hit; i++) hit = $i in changed
      if (!hit) next
      dir = substr(pkg, length(repo) + 1)
      for (i = 1; i <= n; i++) if (dir == a[i] || index(dir, a[i] "/") == 1) print "./" dir
    }' <<<"$deps" | sort -u
}

# desktop_host_reached: the change reaches the desktop host's Rust. The protos
# and the layout fixture sit in Local-Server's module, and the host builds
# the one and its tests read the other; the host embeds the webview's CSP
# violation log.
desktop_host_reached() {
  has_code '^apps/desktop/src-tauri/|^local-server/proto/|^local-server/internal/app/layout/testdata/|^apps/desktop/src/lib/csp-violation-log[.]ts$'
}

# bats_helper_scope <path>: bats files that source a shared .bash helper.
bats_helper_scope() {
  local f
  # shellcheck disable=SC2016 # Match literal shell syntax in Bats source lines.
  git ls-files -z 'scripts/*.bats' |
    while IFS= read -r -d '' f; do
      if [ -e "$f" ] || [ -L "$f" ]; then
        printf '%s\0' "$f"
      fi
    done |
    xargs -0 awk -v helper="$1" '
      sub(/^[[:space:]]*\.[[:space:]]+"\$\(dirname "\$BATS_TEST_FILENAME"\)\//, "") {
        dir = FILENAME
        sub(/[^\/]+$/, "", dir)
        if (dir $0 == helper "\"") print FILENAME
      }
    '
}

# bats_scope: the bats files that cover the changed scripts: <path>.bats for
# each changed scripts/[lib/]<name>.sh, apps/desktop/scripts/<name>.sh or .bats
# and, for a changed helper, for each script that sources it
# (`. scripts/lib/<name>.sh`, `. "$root/scripts/lib/<name>.sh"`).
bats_scope() (
  set -o pipefail
  local f path
  {
    for f in $(grep -E '^(scripts/(lib/)?|apps/desktop/scripts/)[^/]+\.(sh|bats)$' <<<"$changed" || true); do
      path=${f%.*}
      echo "$path.bats"
      grep -lE "^[[:space:]]*\. \"?(\\\$root/)?$path\.sh\"?$" scripts/*.sh scripts/lib/*.sh | sed 's/\.sh$/.bats/' || true
    done
    for f in $(grep -E '^scripts/lib/[^/]+\.bash$' <<<"$changed" || true); do
      bats_helper_scope "$f" || return 1
    done
  } | sort -u | { existing || true; }
)
