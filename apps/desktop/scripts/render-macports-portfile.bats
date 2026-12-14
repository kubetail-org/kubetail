#!/usr/bin/env bats

# A copy of the script in a scratch repo, with the real template, run on a
# stand-in vendored source archive with known Go and Rust pins. Archive paths
# are relative to the scratch directory, since Git for Windows' tar reads a
# drive letter as a remote host. The template's lines are matched up to
# trailing space, since a Windows checkout may give it CRLF endings.
setup() {
  command -v envsubst >/dev/null || skip "needs envsubst"
  openssl dgst -rmd160 </dev/null >/dev/null 2>&1 || skip "needs openssl with RIPEMD-160"
  scripts="$(dirname "$BATS_TEST_FILENAME")"
  repo="$BATS_TEST_TMPDIR/repo"
  mkdir -p "$repo/apps/desktop/scripts" "$repo/.github/ci-config/macports-desktop"
  cp "$scripts/render-macports-portfile.sh" "$repo/apps/desktop/scripts/"
  cp "$scripts/../../../.github/ci-config/macports-desktop/Portfile.tmpl" "$repo/.github/ci-config/macports-desktop/"
  go_mod=$'module github.com/kubetail-org/kubetail/local-server\n\ngo 1.26.11\n\ntoolchain go1.27.0\n'
  rust_toolchain=$'[toolchain]\nchannel = "1.99.1"\ncomponents = ["rustfmt"]\n'
  cd "$BATS_TEST_TMPDIR"
  archive=kubetail-desktop-1.2.3-vendored.tar.gz
  archive 1.2.3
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
  has "[[:space:]]+rmd160[[:space:]]+$(openssl dgst -rmd160 "$archive" | awk '{print $NF}') \\\\"
  has "[[:space:]]+sha256[[:space:]]+$(openssl dgst -sha256 "$archive" | awk '{print $NF}') \\\\"
  has "[[:space:]]+size[[:space:]]+$(wc -c <"$archive" | tr -d ' ')"
}

@test "it requires the Go and Rust the archive pins" {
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

@test "the daily check's 0.0.0-g<sha> renders its version" {
  version=0.0.0-g0123456789ab
  archive=kubetail-desktop-$version-vendored.tar.gz
  archive "$version"
  render "$version" "$archive"
  [ "$status" -eq 0 ]
  has "go\.setup[[:space:]]+github\.com/kubetail-org/kubetail $version desktop/v"
}

@test "an rc or any other version fails" {
  for version in 1.2.3-rc.1 0.0.0-g0123 0.0.0-g0123456789AB 1.2.3-g0123456789ab \
    1.2 v1.2.3 $'1.2.3\nmain'; do
    render "$version" "$archive"
    [ "$status" -eq 1 ]
    [[ "$output" == "not a desktop final or 0.0.0-g<sha>: $version" ]]
  done
}

@test "an archive of another version fails" {
  render 1.2.4 "$archive"
  [ "$status" -eq 1 ]
  [[ "$output" == "not the vendored source archive of 1.2.4: $archive" ]]
}

@test "an archive whose go.mod has no go line fails" {
  go_mod=$'module github.com/kubetail-org/kubetail/local-server\n'
  archive 1.2.3
  render 1.2.3 "$archive"
  [ "$status" -eq 1 ]
  [[ "$output" == *"no go line in the archive's local-server/go.mod"* ]]
}

@test "a missing archive fails with the usage" {
  render 1.2.3
  [ "$status" -ne 0 ]
  [[ "$output" == *"usage: render-macports-portfile.sh <version> <archive>"* ]]
}
