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
  mkdir -p "$repo/apps/desktop/scripts" "$repo/.github/ci-config/copr"
  cp "$scripts/render-copr-spec.sh" "$repo/apps/desktop/scripts/"
  cp "$scripts/../../../.github/ci-config/copr/kubetail-desktop.spec.tmpl" "$repo/.github/ci-config/copr/"
  go_mod=$'module github.com/kubetail-org/kubetail/local-server\n\ngo 1.26.11\n\ntoolchain go1.27.0\n'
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
  run bash "$repo/apps/desktop/scripts/render-copr-spec.sh" "$@"
}

# has <ERE>: a line of the output matches, up to trailing space.
has() {
  grep -qE "^$1[[:space:]]*\$" <<<"$output"
}

@test "a final renders as Version <x>.<y>.<z>, Release 1" {
  archive 1.2.3
  render 1.2.3 kubetail-desktop-1.2.3-vendored.tar.gz
  [ "$status" -eq 0 ]
  has '%global semver 1\.2\.3'
  has 'Version:[[:space:]]+1\.2\.3'
  has 'Release:[[:space:]]+1%\{\?dist\}'
  has '- Release 1\.2\.3'
  has '\* [A-Z][a-z]{2} [A-Z][a-z]{2} [0-9]{2} [0-9]{4} kubetail-bot <bot@kubetail\.com> - 1\.2\.3-1'
}

@test "a prerelease renders as Release 0.<prerelease>, before its final" {
  archive 1.2.3-rc.1
  render 1.2.3-rc.1 kubetail-desktop-1.2.3-rc.1-vendored.tar.gz
  [ "$status" -eq 0 ]
  has '%global semver 1\.2\.3-rc\.1'
  has 'Version:[[:space:]]+1\.2\.3'
  has 'Release:[[:space:]]+0\.rc\.1%\{\?dist\}'
}

@test "the commit version check-builds-desktop.yml builds maps as its plan job does" {
  archive 0.0.0-g0123456789ab
  render 0.0.0-g0123456789ab kubetail-desktop-0.0.0-g0123456789ab-vendored.tar.gz
  [ "$status" -eq 0 ]
  has 'Version:[[:space:]]+0\.0\.0'
  has 'Release:[[:space:]]+0\.g0123456789ab%\{\?dist\}'
}

@test "it requires the Go and Rust the archive pins" {
  archive 1.2.3
  render 1.2.3 kubetail-desktop-1.2.3-vendored.tar.gz
  [ "$status" -eq 0 ]
  has 'BuildRequires:[[:space:]]+golang >= 1\.26\.11'
  has 'BuildRequires:[[:space:]]+rust >= 1\.99\.1'
  has 'BuildRequires:[[:space:]]+cargo >= 1\.99\.1'
}

@test "it expands every variable of the template" {
  archive 1.2.3
  render 1.2.3 kubetail-desktop-1.2.3-vendored.tar.gz
  [ "$status" -eq 0 ]
  [[ "$output" != *'${'* ]]
}

@test "a version that is not SemVer without build metadata fails" {
  for version in 1.2 v1.2.3 1.2.3+build 1.2.3-rc-1 1.2.3- $'1.2.3\nmain'; do
    render "$version" kubetail-desktop-1.2.3-vendored.tar.gz
    [ "$status" -eq 1 ]
    [[ "$output" == "not a SemVer version without build metadata: $version" ]]
  done
}

@test "an archive of another version fails" {
  archive 1.2.3
  render 1.2.4 kubetail-desktop-1.2.3-vendored.tar.gz
  [ "$status" -eq 1 ]
  [[ "$output" == "not the vendored source archive of 1.2.4: kubetail-desktop-1.2.3-vendored.tar.gz" ]]
}

@test "a missing archive fails with the usage" {
  render 1.2.3
  [ "$status" -ne 0 ]
  [[ "$output" == *"usage: render-copr-spec.sh <version> <archive>"* ]]
}

@test "an archive whose go.mod has no go line fails" {
  go_mod=$'module github.com/kubetail-org/kubetail/local-server\n'
  archive 1.2.3
  render 1.2.3 kubetail-desktop-1.2.3-vendored.tar.gz
  [ "$status" -eq 1 ]
  [[ "$output" == *"no go line in the archive's local-server/go.mod"* ]]
}
