#!/usr/bin/env bats

# A copy of the script in a scratch repo, with the real templates, run on a
# stand-in vendored source archive with known Go and Rust pins. Archive paths
# are relative to the scratch directory, since Git for Windows' tar reads a
# drive letter as a remote host. The templates' lines are matched up to
# trailing space, since a Windows checkout may give them CRLF endings.
setup() {
  command -v envsubst >/dev/null || skip "needs envsubst"
  command -v sha256sum >/dev/null || skip "needs sha256sum"
  scripts="$(dirname "$BATS_TEST_FILENAME")"
  repo="$BATS_TEST_TMPDIR/repo"
  mkdir -p "$repo/apps/desktop/scripts" "$repo/.github/ci-config/obs"
  cp "$scripts/render-obs-package.sh" "$repo/apps/desktop/scripts/"
  cp -R "$scripts/../../../.github/ci-config/obs/kubetail-desktop" "$repo/.github/ci-config/obs/"
  go_mod=$'module github.com/kubetail-org/kubetail/local-server\n\ngo 1.26.11\n\ntoolchain go1.27.0\n'
  rust_toolchain=$'[toolchain]\nchannel = "1.99.1"\ncomponents = ["rustfmt"]\n'
  cd "$BATS_TEST_TMPDIR"
  out=out/obs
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
  run bash "$repo/apps/desktop/scripts/render-obs-package.sh" "$@"
}

# has <file> <ERE>: a line of the rendered file matches, up to trailing space.
has() {
  grep -qE "^$2[[:space:]]*\$" "$out/$1"
}

@test "it renders the _service and the spec into a new out dir" {
  archive 1.2.3
  render 1.2.3 kubetail-desktop-1.2.3-vendored.tar.gz "$out"
  [ "$status" -eq 0 ]
  [ "$output" = "" ]
  [ "$(ls "$out")" = $'_service\nkubetail-desktop.spec' ]
}

@test "the _service downloads the release's archive and checks its SHA-256" {
  archive 1.2.3
  render 1.2.3 kubetail-desktop-1.2.3-vendored.tar.gz "$out"
  [ "$status" -eq 0 ]
  has _service '[[:space:]]+<param name="path">/kubetail-org/kubetail/releases/download/desktop%2Fv1\.2\.3/kubetail-desktop-1\.2\.3-vendored\.tar\.gz</param>'
  has _service '[[:space:]]+<param name="filename">kubetail-desktop-1\.2\.3-vendored\.tar\.gz</param>'
  sha256="$(sha256sum kubetail-desktop-1.2.3-vendored.tar.gz | cut -d ' ' -f 1)"
  has _service "[[:space:]]+<param name=\"checksum\">$sha256</param>"
}

@test "a final renders as Version <x>.<y>.<z>, Release 1" {
  archive 1.2.3
  render 1.2.3 kubetail-desktop-1.2.3-vendored.tar.gz "$out"
  [ "$status" -eq 0 ]
  has kubetail-desktop.spec 'Version:[[:space:]]+1\.2\.3'
  has kubetail-desktop.spec 'Release:[[:space:]]+1%\{\?dist\}'
  has kubetail-desktop.spec 'Source0:[[:space:]]+kubetail-desktop-1\.2\.3-vendored\.tar\.gz'
  has kubetail-desktop.spec '%setup -q -n kubetail-desktop-1\.2\.3'
  has kubetail-desktop.spec '\* [A-Z][a-z]{2} [A-Z][a-z]{2} [0-9]{2} [0-9]{4} kubetail-bot <bot@kubetail\.com> - 1\.2\.3-1'
}

@test "a prerelease renders as Release 0.<prerelease> with its hyphens as dots" {
  archive 1.2.3-rc.1-x
  render 1.2.3-rc.1-x kubetail-desktop-1.2.3-rc.1-x-vendored.tar.gz "$out"
  [ "$status" -eq 0 ]
  has kubetail-desktop.spec 'Version:[[:space:]]+1\.2\.3'
  has kubetail-desktop.spec 'Release:[[:space:]]+0\.rc\.1\.x%\{\?dist\}'
  has kubetail-desktop.spec '%setup -q -n kubetail-desktop-1\.2\.3-rc\.1-x'
}

@test "the commit version check-builds-desktop.yml builds maps as its plan job does" {
  archive 0.0.0-g0123456789ab
  render 0.0.0-g0123456789ab kubetail-desktop-0.0.0-g0123456789ab-vendored.tar.gz "$out"
  [ "$status" -eq 0 ]
  has kubetail-desktop.spec 'Version:[[:space:]]+0\.0\.0'
  has kubetail-desktop.spec 'Release:[[:space:]]+0\.g0123456789ab%\{\?dist\}'
}

@test "it requires Go and Rust at least as new as the major.minor the archive pins" {
  archive 1.2.3
  render 1.2.3 kubetail-desktop-1.2.3-vendored.tar.gz "$out"
  [ "$status" -eq 0 ]
  has kubetail-desktop.spec 'BuildRequires:[[:space:]]+golang\(API\) >= 1\.26'
  has kubetail-desktop.spec 'BuildRequires:[[:space:]]+rust >= 1\.99'
  has kubetail-desktop.spec 'BuildRequires:[[:space:]]+cargo >= 1\.99'
}

@test "it expands every variable of the templates" {
  archive 1.2.3
  render 1.2.3 kubetail-desktop-1.2.3-vendored.tar.gz "$out"
  [ "$status" -eq 0 ]
  run grep -F '${' "$out/_service" "$out/kubetail-desktop.spec"
  [ "$status" -eq 1 ]
}

@test "a version with build metadata or no patch fails" {
  for version in 1.2 v1.2.3 1.2.3+build $'1.2.3\nmain'; do
    render "$version" kubetail-desktop-1.2.3-vendored.tar.gz "$out"
    [ "$status" -eq 1 ]
    [[ "$output" == "not a version without build metadata: $version" ]]
  done
  [ ! -e "$out" ]
}

@test "an archive of another version fails" {
  archive 1.2.3
  render 1.2.4 kubetail-desktop-1.2.3-vendored.tar.gz "$out"
  [ "$status" -eq 1 ]
  [[ "$output" == "not the vendored source archive of 1.2.4: kubetail-desktop-1.2.3-vendored.tar.gz" ]]
  [ ! -e "$out" ]
}

@test "a missing argument fails with the usage" {
  render 1.2.3 kubetail-desktop-1.2.3-vendored.tar.gz
  [ "$status" -ne 0 ]
  [[ "$output" == *"usage: render-obs-package.sh <version> <archive> <out dir>"* ]]
}

@test "an archive whose rust-toolchain.toml has no channel fails" {
  rust_toolchain=$'[toolchain]\n'
  archive 1.2.3
  render 1.2.3 kubetail-desktop-1.2.3-vendored.tar.gz "$out"
  [ "$status" -eq 1 ]
  [[ "$output" == *"or Rust channel in its src-tauri/rust-toolchain.toml"* ]]
}
