#!/usr/bin/env bats

# A copy of the script in a scratch repo, with the real template, run on a
# stand-in vendored source archive with known Go and Rust pins. Archive paths
# are relative to the scratch directory, since Git for Windows' tar reads a
# drive letter as a remote host. The template's lines are matched up to
# trailing space, since a Windows checkout may give it CRLF endings.
setup() {
  command -v envsubst >/dev/null || skip "needs envsubst"
  scripts="$(dirname "$BATS_TEST_FILENAME")"
  repo="$BATS_TEST_TMPDIR/repo"
  mkdir -p "$repo/apps/desktop/scripts" "$repo/.github/ci-config/guru/kubetail-desktop"
  cp "$scripts/render-guru-ebuild.sh" "$repo/apps/desktop/scripts/"
  cp "$scripts/../../../.github/ci-config/guru/kubetail-desktop/kubetail-desktop.ebuild.tmpl" \
    "$repo/.github/ci-config/guru/kubetail-desktop/"
  go_mod=$'module github.com/kubetail-org/kubetail/local-server\n\ngo 1.27.4\n\ntoolchain go1.28.0\n'
  rust_toolchain=$'[toolchain]\nchannel = "1.99.1"\ncomponents = ["rustfmt"]\n'
  cd "$BATS_TEST_TMPDIR"
}

# archive <version>: writes kubetail-desktop-<version>-vendored.tar.gz, which
# holds only what the script reads: $go_mod and $rust_toolchain.
archive() {
  local tree="src/kubetail-desktop-$1/apps/desktop"
  mkdir -p "src/kubetail-desktop-$1/local-server" "$tree/src-tauri"
  printf '%s' "$go_mod" >"src/kubetail-desktop-$1/local-server/go.mod"
  printf '%s' "$rust_toolchain" >"$tree/src-tauri/rust-toolchain.toml"
  (cd src && tar -czf "../kubetail-desktop-$1-vendored.tar.gz" "kubetail-desktop-$1")
}

render() {
  run bash "$repo/apps/desktop/scripts/render-guru-ebuild.sh" "$@"
}

# has <ERE>: a line of the output matches, up to trailing space.
has() {
  grep -qE "^$1[[:space:]]*\$" <<<"$output"
}

@test "it requires the Go and Rust the archive pins" {
  archive 1.2.3
  render kubetail-desktop-1.2.3-vendored.tar.gz
  [ "$status" -eq 0 ]
  has 'RUST_MIN_VER="1\.99\.1"'
  has '[[:space:]]+>=dev-lang/go-1\.27\.4'
}

@test "it expands every variable of the template and leaves Portage's" {
  archive 1.2.3
  render kubetail-desktop-1.2.3-vendored.tar.gz
  [ "$status" -eq 0 ]
  [[ "$output" != *'${GO_VERSION}'* ]]
  [[ "$output" != *'${RUST_VERSION}'* ]]
  has 'S="\$\{WORKDIR\}/\$\{P\}/apps/desktop"'
}

@test "a file that is not a kubetail-desktop vendored source archive fails" {
  render kubetail-1.2.3-vendored.tar.gz
  [ "$status" -eq 1 ]
  [[ "$output" == "not a kubetail-desktop vendored source archive: kubetail-1.2.3-vendored.tar.gz" ]]
}

@test "a missing archive fails with the usage" {
  render
  [ "$status" -ne 0 ]
  [[ "$output" == *"usage: render-guru-ebuild.sh <archive>"* ]]
}

@test "an archive whose go.mod has no go line fails" {
  go_mod=$'module github.com/kubetail-org/kubetail/local-server\n'
  archive 1.2.3
  render kubetail-desktop-1.2.3-vendored.tar.gz
  [ "$status" -eq 1 ]
  [[ "$output" == *"no go line in kubetail-desktop-1.2.3-vendored.tar.gz's local-server/go.mod"* ]]
}

@test "an archive whose rust-toolchain.toml has no channel fails" {
  rust_toolchain=$'[toolchain]\n'
  archive 1.2.3
  render kubetail-desktop-1.2.3-vendored.tar.gz
  [ "$status" -eq 1 ]
  [[ "$output" == *"or channel in its src-tauri/rust-toolchain.toml"* ]]
}
