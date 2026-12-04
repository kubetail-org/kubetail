#!/usr/bin/env bats

# A copy of the script in a scratch repo, with the real template, known Go and
# Rust pins and a stand-in archive of known bytes. The template's lines are
# matched up to trailing space, since a Windows checkout may give it CRLF
# endings.
setup() {
  command -v envsubst >/dev/null || skip "needs envsubst"
  openssl dgst -rmd160 </dev/null >/dev/null 2>&1 || skip "needs openssl with RIPEMD-160"
  scripts="$(dirname "$BATS_TEST_FILENAME")"
  repo="$BATS_TEST_TMPDIR/repo"
  mkdir -p "$repo/apps/desktop/scripts" "$repo/apps/desktop/sidecar" \
    "$repo/apps/desktop/src-tauri" "$repo/.github/ci-config/macports-desktop"
  cp "$scripts/render-macports-portfile.sh" "$repo/apps/desktop/scripts/"
  cp "$scripts/../../../.github/ci-config/macports-desktop/Portfile.tmpl" "$repo/.github/ci-config/macports-desktop/"
  printf 'module github.com/kubetail-org/kubetail/apps/desktop/sidecar\n\ngo 1.26.11\n\ntoolchain go1.27.0\n' \
    >"$repo/apps/desktop/sidecar/go.mod"
  printf '[toolchain]\nchannel = "1.99.1"\ncomponents = ["rustfmt"]\n' >"$repo/apps/desktop/src-tauri/rust-toolchain.toml"
  archive="$BATS_TEST_TMPDIR/kubetail-desktop-1.2.3-vendored.tar.gz"
  printf 'vendored source\n' >"$archive"
}

render() {
  run bash "$repo/apps/desktop/scripts/render-macports-portfile.sh" "$@"
}

# has <ERE>: a line of the output matches, up to trailing space.
has() {
  grep -qE "^$1[[:space:]]*\$" <<<"$output"
}

@test "a final renders its version" {
  render 1.2.3 "$archive"
  [ "$status" -eq 0 ]
  has 'go\.setup[[:space:]]+github\.com/kubetail-org/kubetail 1\.2\.3 desktop/v'
}

@test "it checks the archive's size, RIPEMD-160 and SHA-256" {
  render 1.2.3 "$archive"
  [ "$status" -eq 0 ]
  has '[[:space:]]+rmd160[[:space:]]+b10621b7314f93ff3c8ba123d7a38650eb1ad0b8 \\'
  has '[[:space:]]+sha256[[:space:]]+b1149aab4ebb29ab67062285b6ce2f3a7585d83d75c595e71666d02265adf9fd \\'
  has '[[:space:]]+size[[:space:]]+16'
}

@test "it requires the Go and Rust the repo pins" {
  render 1.2.3 "$archive"
  [ "$status" -eq 0 ]
  has 'go\.toolchain_min[[:space:]]+1\.26\.11'
  has 'set rust_min[[:space:]]+1\.99\.1'
}

@test "it leaves the Portfile's own Tcl variables to MacPorts" {
  render 1.2.3 "$archive"
  [ "$status" -eq 0 ]
  has 'distname[[:space:]]+kubetail-desktop-\$\{version\}-vendored'
  has 'checksums[[:space:]]+\$\{distname\}\$\{extract\.suffix\} \\'
}

@test "a prerelease fails, since a MacPorts version carries none" {
  for version in 1.2.3-rc.1 0.0.0-g0123456789ab 1.2 v1.2.3 $'1.2.3\nmain'; do
    render "$version" "$archive"
    [ "$status" -eq 1 ]
    [[ "$output" == "not a desktop final: $version" ]]
  done
}

@test "an archive of another version fails" {
  render 1.2.4 "$archive"
  [ "$status" -eq 1 ]
  [[ "$output" == "not the vendored source archive of 1.2.4: $archive" ]]
}

@test "a missing archive fails with the usage" {
  render 1.2.3
  [ "$status" -ne 0 ]
  [[ "$output" == *"usage: render-macports-portfile.sh <version> <archive>"* ]]
}
