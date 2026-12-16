#!/usr/bin/env bats

# go stubbed: it logs each call, and the CGO_ENABLED each list runs under,
# reports GOOS as $FAKE_GOOS, lists two Local Server packages of which b splits by
# OS, and writes each file a profile or coverignore names.
setup() {
  bin="$BATS_TEST_TMPDIR/bin"
  mkdir -p "$bin"
  export GO_LOG="$BATS_TEST_TMPDIR/go.log"
  export FAKE_GOOS=linux
  cat >"$bin/go" <<'EOF'
#!/bin/sh
echo "go $*" >>"$GO_LOG"
case "$1" in
env) echo "$FAKE_GOOS" ;;
list)
  echo "list under CGO_ENABLED=${CGO_ENABLED-unset}" >>"$GO_LOG"
  echo "example.com/a [a.go] [a_test.go] []"
  if [ "${GOOS:-$FAKE_GOOS}" = linux ]; then echo "example.com/b [b_linux.go] [] []"; else echo "example.com/b [b_other.go] [] []"; fi
  ;;
esac
for arg in "$@"; do
  case "$prev/$arg" in
  -o/*) : >"$arg" ;;
  esac
  case "$arg" in
  -coverprofile=*) : >"${arg#-coverprofile=}" ;;
  esac
  prev=$arg
done
EOF
  chmod +x "$bin/go"
  PATH="$bin:$PATH"
  script="$BATS_TEST_DIRNAME/cover-profile.sh"
  out="$BATS_TEST_TMPDIR/profile.out"
}

@test "an unknown area fails" {
  run bash "$script" nope "$out"
  [ "$status" -eq 2 ]
  [[ "$output" == *"usage:"* ]]
}

@test "a missing output path fails" {
  run bash "$script" libs
  [ "$status" -eq 2 ]
  [[ "$output" == *"usage:"* ]]
}

@test "a Go area writes its profile, counting every package of the area" {
  run bash "$script" cli "$out"
  [ "$status" -eq 0 ]
  [ -f "$out" ]
  grep -q -- "go test -timeout 20m -covermode=atomic -coverpkg=github.com/kubetail-org/kubetail/cli/...,github.com/kubetail-org/kubetail/dashboard/... -coverprofile=.* ./cli/... ./dashboard/...$" "$GO_LOG"
  grep -q -- "go run ./coverignore -dir .. -o $out " "$GO_LOG"
}

@test "a leg is the server's alone" {
  run bash "$script" libs "$out" linux
  [ "$status" -eq 2 ]
  [[ "$output" == *"local-server"* ]]
}

@test "a leg must name this host's GOOS" {
  run bash "$script" local-server "$out" windows
  [ "$status" -eq 2 ]
  [[ "$output" == *"windows"*"linux"* ]]
}

@test "the server's linux leg runs every package, then the debug pass" {
  run bash "$script" local-server "$out" linux
  [ "$status" -eq 0 ]
  grep -q -- "go test -timeout 30m -covermode=atomic -coverpkg=./... -coverprofile=.*/untagged.out ./...$" "$GO_LOG"
  grep -q -- "go test -tags debug " "$GO_LOG"
  grep -q -- "go run ./coverignore -dir ../local-server -o $out .*/untagged.out .*/debug.out$" "$GO_LOG"
}

@test "the server with no leg runs every package and the debug pass on any OS" {
  FAKE_GOOS=darwin run bash "$script" local-server "$out"
  [ "$status" -eq 0 ]
  grep -q -- "-coverprofile=.*/untagged.out ./...$" "$GO_LOG"
  grep -q -- "go test -tags debug " "$GO_LOG"
}

@test "the server's other legs run only the packages that split by OS, with no debug pass" {
  FAKE_GOOS=darwin run bash "$script" local-server "$out" darwin
  [ "$status" -eq 0 ]
  grep -q -- "-coverprofile=.*/untagged.out example.com/b$" "$GO_LOG"
  run grep -q -- "-tags debug" "$GO_LOG"
  [ "$status" -eq 1 ]
}

@test "the server's other legs list its packages as the release builds them" {
  CGO_ENABLED=0 FAKE_GOOS=darwin run bash "$script" local-server "$out" darwin
  [ "$status" -eq 0 ]
  [ "$(grep -c "^list under CGO_ENABLED=1$" "$GO_LOG")" -eq 2 ]
  run grep -q "^list under CGO_ENABLED=[^1]" "$GO_LOG"
  [ "$status" -eq 1 ]
}

@test "every server leg but macOS's builds without cgo" {
  CGO_ENABLED=1 FAKE_GOOS=windows run bash "$script" local-server "$out" windows
  [ "$status" -eq 0 ]
  [ "$(grep -c "^list under CGO_ENABLED=0$" "$GO_LOG")" -eq 2 ]
  run grep -q "^list under CGO_ENABLED=[^0]" "$GO_LOG"
  [ "$status" -eq 1 ]
}

@test "the server's other legs run a package whose tests alone split by OS" {
  cat >"$bin/go" <<'EOF'
#!/bin/sh
echo "go $*" >>"$GO_LOG"
case "$1" in
env) echo windows ;;
list)
  case "$*" in *'{{.TestGoFiles}} {{.XTestGoFiles}}'*) ;; *) exit 1 ;; esac
  if [ "${GOOS:-windows}" = linux ]; then echo "example.com/c [c.go] [] []"; else echo "example.com/c [c.go] [c_windows_test.go] []"; fi
  ;;
esac
EOF
  run bash "$script" local-server "$out" windows
  [ "$status" -eq 0 ]
  grep -q -- "-coverprofile=.*/untagged.out example.com/c$" "$GO_LOG"
}

@test "the server's other legs run a package whose cgo files alone split by OS" {
  cat >"$bin/go" <<'EOF'
#!/bin/sh
echo "go $*" >>"$GO_LOG"
case "$1" in
env) echo darwin ;;
list)
  case "$*" in *'{{.GoFiles}} {{.CgoFiles}}'*) ;; *) exit 1 ;; esac
  if [ "${GOOS:-darwin}" = linux ]; then echo "example.com/d [d.go] [] [] []"; else echo "example.com/d [d.go] [native_darwin.go] [] []"; fi
  ;;
esac
EOF
  run bash "$script" local-server "$out" darwin
  [ "$status" -eq 0 ]
  grep -q -- "-coverprofile=.*/untagged.out example.com/d$" "$GO_LOG"
}

@test "the server's other legs fail when no package splits by OS" {
  cat >"$bin/go" <<'EOF'
#!/bin/sh
case "$1" in
env) echo darwin ;;
list) echo "example.com/a [a.go] [] []" ;;
esac
EOF
  run bash "$script" local-server "$out" darwin
  [ "$status" -eq 1 ]
  [[ "$output" == *"no server package splits by OS on darwin"* ]]
}

@test "a failing test fails the profile" {
  printf '#!/bin/sh\n[ "$1" != test ] || exit 1\n' >"$bin/go"
  run bash "$script" libs "$out"
  [ "$status" -ne 0 ]
}

@test "the desktop host builds the server, then measures the host" {
  printf '#!/bin/sh\necho "cargo $*" >>"$GO_LOG"\nfor a; do [ "$prev" = --output-path ] && : >"$a"; prev=$a; done; exit 0\n' >"$bin/cargo"
  printf '#!/bin/sh\nexit 0\n' >"$bin/rustup"
  chmod +x "$bin/cargo" "$bin/rustup"
  # A triple with no binary, so the Local Server builds whatever this checkout holds.
  KUBETAIL_HOST_TRIPLE=bats-no-such-triple run bash "$script" desktop-host "$out"
  [ "$status" -eq 0 ]
  [ -f "$out" ]
  build=$(grep -n "go run scripts/build-server.go" "$GO_LOG" | cut -d: -f1)
  measure=$(grep -n "cargo llvm-cov --lcov" "$GO_LOG" | cut -d: -f1)
  [ -n "$build" ] && [ -n "$measure" ] && [ "$build" -lt "$measure" ]
}

# vitest_tree: a copy of the script in a temporary tree, with pnpm stubbed to
# log each call and write the app's lcov.info there, so the checkout's
# coverage/ is untouched.
vitest_tree() {
  tree="$BATS_TEST_TMPDIR/tree"
  mkdir -p "$tree/scripts"
  cp "$script" "$tree/scripts/"
  cat >"$bin/pnpm" <<'STUB'
#!/bin/sh
echo "pnpm $*" >>"$GO_LOG"
if [ "$3" = exec ]; then
  mkdir -p "$2/coverage"
  echo "TN:" >"$2/coverage/lcov.info"
fi
STUB
  chmod +x "$bin/pnpm"
}

@test "a Vitest area copies its LCOV file to the output" {
  vitest_tree
  run bash "$tree/scripts/cover-profile.sh" web "$out"
  [ "$status" -eq 0 ]
  [ "$(cat "$out")" = "TN:" ]
}

@test "a Vitest area installs, unless make has" {
  vitest_tree
  run bash "$tree/scripts/cover-profile.sh" web "$out"
  [ "$status" -eq 0 ]
  grep -qx "pnpm -C apps/web install --frozen-lockfile" "$GO_LOG"
  : >"$GO_LOG"
  PNPM_INSTALLED=1 run bash "$tree/scripts/cover-profile.sh" web "$out"
  [ "$status" -eq 0 ]
  [[ "$(cat "$GO_LOG")" != *install* ]]
  grep -q "pnpm -C apps/web exec vitest run" "$GO_LOG"
}

@test "a Vitest area accepts its own LCOV file as the output" {
  vitest_tree
  run bash "$tree/scripts/cover-profile.sh" desktop-webview apps/desktop/coverage/lcov.info
  [ "$status" -eq 0 ]
  [ "$(cat "$tree/apps/desktop/coverage/lcov.info")" = "TN:" ]
}
