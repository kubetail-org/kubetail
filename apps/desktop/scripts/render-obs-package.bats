#!/usr/bin/env bats

# A copy of the script in a scratch repo, with the real templates and known Go
# and Rust pins. The templates' lines are matched up to trailing space, since
# a Windows checkout may give them CRLF endings.
setup() {
  command -v envsubst >/dev/null || skip "needs envsubst"
  scripts="$(dirname "$BATS_TEST_FILENAME")"
  repo="$BATS_TEST_TMPDIR/repo"
  mkdir -p "$repo/apps/desktop/scripts" "$repo/apps/desktop/sidecar" \
    "$repo/apps/desktop/src-tauri" "$repo/.github/ci-config/obs"
  cp "$scripts/render-obs-package.sh" "$repo/apps/desktop/scripts/"
  cp -R "$scripts/../../../.github/ci-config/obs/kubetail-desktop" "$repo/.github/ci-config/obs/"
  printf 'module github.com/kubetail-org/kubetail/apps/desktop/sidecar\n\ngo 1.26.11\n\ntoolchain go1.27.0\n' \
    >"$repo/apps/desktop/sidecar/go.mod"
  printf '[toolchain]\nchannel = "1.99.1"\ncomponents = ["rustfmt"]\n' >"$repo/apps/desktop/src-tauri/rust-toolchain.toml"
  sha256=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
  out="$BATS_TEST_TMPDIR/out/obs"
}

render() {
  run bash "$repo/apps/desktop/scripts/render-obs-package.sh" "$@"
}

# has <file> <ERE>: a line of the rendered file matches, up to trailing space.
has() {
  grep -qE "^$2[[:space:]]*\$" "$out/$1"
}

@test "it renders the _service and the spec into a new out dir" {
  render 1.2.3 "$sha256" "$out"
  [ "$status" -eq 0 ]
  [ "$output" = "" ]
  [ "$(ls "$out")" = $'_service\nkubetail-desktop.spec' ]
}

@test "the _service downloads the release's archive and checks its SHA-256" {
  render 1.2.3 "$sha256" "$out"
  [ "$status" -eq 0 ]
  has _service '[[:space:]]+<param name="path">/kubetail-org/kubetail/releases/download/desktop%2Fv1\.2\.3/kubetail-desktop-1\.2\.3-vendored\.tar\.gz</param>'
  has _service '[[:space:]]+<param name="filename">kubetail-desktop-1\.2\.3-vendored\.tar\.gz</param>'
  has _service "[[:space:]]+<param name=\"checksum\">$sha256</param>"
}

@test "a final renders as Version <x>.<y>.<z>, Release 1" {
  render 1.2.3 "$sha256" "$out"
  [ "$status" -eq 0 ]
  has kubetail-desktop.spec 'Version:[[:space:]]+1\.2\.3'
  has kubetail-desktop.spec 'Release:[[:space:]]+1%\{\?dist\}'
  has kubetail-desktop.spec 'Source0:[[:space:]]+kubetail-desktop-1\.2\.3-vendored\.tar\.gz'
  has kubetail-desktop.spec '%setup -q -n kubetail-desktop-1\.2\.3'
  has kubetail-desktop.spec '\* [A-Z][a-z]{2} [A-Z][a-z]{2} [0-9]{2} [0-9]{4} kubetail-bot <bot@kubetail\.com> - 1\.2\.3-1'
}

@test "a prerelease renders as Release 0.<prerelease> with its hyphens as dots" {
  render 1.2.3-rc.1-x "$sha256" "$out"
  [ "$status" -eq 0 ]
  has kubetail-desktop.spec 'Version:[[:space:]]+1\.2\.3'
  has kubetail-desktop.spec 'Release:[[:space:]]+0\.rc\.1\.x%\{\?dist\}'
  has kubetail-desktop.spec '%setup -q -n kubetail-desktop-1\.2\.3-rc\.1-x'
}

@test "the commit version check-builds-desktop.yml builds maps as its plan job does" {
  render 0.0.0-g0123456789ab "$sha256" "$out"
  [ "$status" -eq 0 ]
  has kubetail-desktop.spec 'Version:[[:space:]]+0\.0\.0'
  has kubetail-desktop.spec 'Release:[[:space:]]+0\.g0123456789ab%\{\?dist\}'
}

@test "it requires Go and Rust at least as new as the major.minor the repo pins" {
  render 1.2.3 "$sha256" "$out"
  [ "$status" -eq 0 ]
  has kubetail-desktop.spec 'BuildRequires:[[:space:]]+golang\(API\) >= 1\.26'
  has kubetail-desktop.spec 'BuildRequires:[[:space:]]+rust >= 1\.99'
  has kubetail-desktop.spec 'BuildRequires:[[:space:]]+cargo >= 1\.99'
}

@test "it expands every variable of the templates" {
  render 1.2.3 "$sha256" "$out"
  [ "$status" -eq 0 ]
  run grep -F '${' "$out/_service" "$out/kubetail-desktop.spec"
  [ "$status" -eq 1 ]
}

@test "a version with build metadata or no patch fails" {
  for version in 1.2 v1.2.3 1.2.3+build $'1.2.3\nmain'; do
    render "$version" "$sha256" "$out"
    [ "$status" -eq 1 ]
    [[ "$output" == "not a version without build metadata: $version" ]]
  done
  [ ! -e "$out" ]
}

@test "a checksum that is not a lowercase SHA-256 fails" {
  for sum in "${sha256:1}" "${sha256}0" "$(tr a-f A-F <<<"$sha256")" "sha256:$sha256"; do
    render 1.2.3 "$sum" "$out"
    [ "$status" -eq 1 ]
    [[ "$output" == "not a SHA-256: $sum" ]]
  done
  [ ! -e "$out" ]
}

@test "a missing argument fails with the usage" {
  render 1.2.3 "$sha256"
  [ "$status" -ne 0 ]
  [[ "$output" == *"usage: render-obs-package.sh <version> <sha256> <out dir>"* ]]
}

@test "a rust-toolchain.toml without a channel fails" {
  printf '[toolchain]\n' >"$repo/apps/desktop/src-tauri/rust-toolchain.toml"
  render 1.2.3 "$sha256" "$out"
  [ "$status" -eq 1 ]
  [[ "$output" == *"found no Go version in sidecar/go.mod or Rust channel"* ]]
}
