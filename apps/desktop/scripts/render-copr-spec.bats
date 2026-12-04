#!/usr/bin/env bats

# A copy of the script in a scratch repo, with the real template and known Go
# and Rust pins. The template's lines are matched up to trailing space, since
# a Windows checkout may give it CRLF endings.
setup() {
  command -v envsubst >/dev/null || skip "needs envsubst"
  scripts="$(dirname "$BATS_TEST_FILENAME")"
  repo="$BATS_TEST_TMPDIR/repo"
  mkdir -p "$repo/apps/desktop/scripts" "$repo/apps/desktop/sidecar" \
    "$repo/apps/desktop/src-tauri" "$repo/.github/ci-config/copr"
  cp "$scripts/render-copr-spec.sh" "$repo/apps/desktop/scripts/"
  cp "$scripts/../../../.github/ci-config/copr/kubetail-desktop.spec.tmpl" "$repo/.github/ci-config/copr/"
  printf 'module github.com/kubetail-org/kubetail/apps/desktop/sidecar\n\ngo 1.26.11\n\ntoolchain go1.27.0\n' \
    >"$repo/apps/desktop/sidecar/go.mod"
  printf '[toolchain]\nchannel = "1.99.1"\ncomponents = ["rustfmt"]\n' >"$repo/apps/desktop/src-tauri/rust-toolchain.toml"
}

render() {
  run bash "$repo/apps/desktop/scripts/render-copr-spec.sh" "$@"
}

# has <ERE>: a line of the output matches, up to trailing space.
has() {
  grep -qE "^$1[[:space:]]*\$" <<<"$output"
}

@test "a final renders as Version <x>.<y>.<z>, Release 1" {
  render 1.2.3
  [ "$status" -eq 0 ]
  has '%global semver 1\.2\.3'
  has 'Version:[[:space:]]+1\.2\.3'
  has 'Release:[[:space:]]+1%\{\?dist\}'
  has '- Release 1\.2\.3'
  has '\* [A-Z][a-z]{2} [A-Z][a-z]{2} [0-9]{2} [0-9]{4} kubetail-bot <bot@kubetail\.com> - 1\.2\.3-1'
}

@test "a prerelease renders as Release 0.<prerelease>, before its final" {
  render 1.2.3-rc.1
  [ "$status" -eq 0 ]
  has '%global semver 1\.2\.3-rc\.1'
  has 'Version:[[:space:]]+1\.2\.3'
  has 'Release:[[:space:]]+0\.rc\.1%\{\?dist\}'
}

@test "the commit version check-builds-desktop.yml builds maps as its plan job does" {
  render 0.0.0-g0123456789ab
  [ "$status" -eq 0 ]
  has 'Version:[[:space:]]+0\.0\.0'
  has 'Release:[[:space:]]+0\.g0123456789ab%\{\?dist\}'
}

@test "it requires the Go and Rust the repo pins" {
  render 1.2.3
  [ "$status" -eq 0 ]
  has 'BuildRequires:[[:space:]]+golang >= 1\.26\.11'
  has 'BuildRequires:[[:space:]]+rust >= 1\.99\.1'
  has 'BuildRequires:[[:space:]]+cargo >= 1\.99\.1'
}

@test "it expands every variable of the template" {
  render 1.2.3
  [ "$status" -eq 0 ]
  [[ "$output" != *'${'* ]]
}

@test "a version that is not SemVer without build metadata fails" {
  for version in 1.2 v1.2.3 1.2.3+build 1.2.3-rc-1 1.2.3- $'1.2.3\nmain'; do
    render "$version"
    [ "$status" -eq 1 ]
    [[ "$output" == "not a SemVer version without build metadata: $version" ]]
  done
}

@test "no version fails with the usage" {
  render
  [ "$status" -ne 0 ]
  [[ "$output" == *"usage: render-copr-spec.sh <version>"* ]]
}

@test "a go.mod without a go line fails" {
  printf 'module github.com/kubetail-org/kubetail/apps/desktop/sidecar\n' >"$repo/apps/desktop/sidecar/go.mod"
  render 1.2.3
  [ "$status" -eq 1 ]
  [[ "$output" == *"no go line in sidecar/go.mod"* ]]
}
