#!/usr/bin/env bats

# The script runs from a copy in a temporary git repo whose main has a commit,
# so scripts/lib/changed.sh reads its changes there, with go and rustc stubbed: go
# logs each call with its directory, and rustc reports $FAKE_TRIPLE.
setup() {
  tree="$BATS_TEST_TMPDIR/tree"
  bin="$BATS_TEST_TMPDIR/bin"
  mkdir -p "$tree/scripts/lib" "$tree/apps/desktop/src-tauri/binaries" "$bin"
  cp "$BATS_TEST_DIRNAME/build-desktop-server.sh" "$tree/scripts/"
  cp "$BATS_TEST_DIRNAME/lib/changed.sh" "$tree/scripts/lib/"
  git -C "$tree" init -q -b main
  git -C "$tree" -c user.name=t -c user.email=t@t commit -q --allow-empty -m base
  export BASE=main GO_LOG="$BATS_TEST_TMPDIR/go.log" FAKE_TRIPLE=x86_64-unknown-linux-gnu
  printf '#!/bin/sh\necho "go $* (in ${PWD##*/tree})" >>"$GO_LOG"\n' >"$bin/go"
  printf '#!/bin/sh\necho "host: $FAKE_TRIPLE"\n' >"$bin/rustc"
  chmod +x "$bin/go" "$bin/rustc"
  PATH="$bin:$PATH"
  unset KUBETAIL_HOST_TRIPLE
  script="$tree/scripts/build-desktop-server.sh"
}

@test "no mode fails" {
  run bash "$script"
  [ "$status" -eq 2 ]
  [[ "$output" == *"usage:"* ]]
}

@test "always builds the server" {
  run bash "$script" always
  [ "$status" -eq 0 ]
  [ "$output" = "cd apps/desktop && go run scripts/build-server.go" ]
  grep -qx "go run scripts/build-server.go (in /apps/desktop)" "$GO_LOG"
}

@test "reached builds nothing when the change misses the host" {
  touch "$tree/apps/desktop/src-tauri/notes.md"
  mkdir -p "$tree/apps/desktop/src" && touch "$tree/apps/desktop/src/app.tsx"
  run bash "$script" reached
  [ "$status" -eq 0 ]
  [ -z "$output" ]
  [ ! -e "$GO_LOG" ]
}

@test "reached builds the server when the change reaches the host" {
  touch "$tree/apps/desktop/src-tauri/build.rs"
  run bash "$script" reached
  [ "$status" -eq 0 ]
  grep -q "go run scripts/build-server.go" "$GO_LOG"
}

@test "the empty stub stays in place" {
  touch "$tree/apps/desktop/src-tauri/binaries/kubetail-local-server-$FAKE_TRIPLE"
  run bash "$script" always
  [ "$status" -eq 0 ]
  [ "$output" = "Built no server: apps/desktop/src-tauri/binaries/kubetail-local-server-$FAKE_TRIPLE is the stub." ]
  [ ! -e "$GO_LOG" ]
}

@test "a built server is rebuilt" {
  echo binary >"$tree/apps/desktop/src-tauri/binaries/kubetail-local-server-$FAKE_TRIPLE"
  run bash "$script" always
  [ "$status" -eq 0 ]
  grep -q "go run scripts/build-server.go" "$GO_LOG"
}

@test "a Windows triple's stub ends in .exe" {
  FAKE_TRIPLE=x86_64-pc-windows-msvc
  touch "$tree/apps/desktop/src-tauri/binaries/kubetail-local-server-$FAKE_TRIPLE.exe"
  run bash "$script" always
  [ "$status" -eq 0 ]
  [[ "$output" == "Built no server: "*"-$FAKE_TRIPLE.exe is the stub." ]]
}

@test "KUBETAIL_HOST_TRIPLE names the triple in place of rustc" {
  touch "$tree/apps/desktop/src-tauri/binaries/kubetail-local-server-aarch64-apple-darwin"
  KUBETAIL_HOST_TRIPLE=aarch64-apple-darwin run bash "$script" always
  [ "$status" -eq 0 ]
  [[ "$output" == *"-aarch64-apple-darwin is the stub." ]]
}
