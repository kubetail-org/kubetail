#!/usr/bin/env bats

# A copy of the script in a scratch repo, with the real templates, run on a
# stand-in SHA256SUMS. Lines are matched up to trailing space, since a Windows
# checkout may give the templates CRLF endings.
setup() {
  command -v envsubst >/dev/null || skip "needs envsubst"
  scripts="$(dirname "$BATS_TEST_FILENAME")"
  repo="$BATS_TEST_TMPDIR/repo"
  mkdir -p "$repo/apps/desktop/scripts" "$repo/.github/ci-config"
  cp "$scripts/render-chocolatey-package.sh" "$repo/apps/desktop/scripts/"
  cp -R "$scripts/../../../.github/ci-config/chocolatey-desktop" "$repo/.github/ci-config/"
  amd64="$(printf 'a%.0s' {1..64})"
  arm64="$(printf 'b%.0s' {1..64})"
  cd "$BATS_TEST_TMPDIR"
}

# sums <version>: writes SHA256SUMS with both MSIs of <version> and an asset
# of another kind.
sums() {
  printf '%s  %s\n' \
    "$(printf 'c%.0s' {1..64})" "kubetail-desktop-$1-darwin-universal.dmg" \
    "$amd64" "kubetail-desktop-$1-windows-amd64.msi" \
    "$arm64" "kubetail-desktop-$1-windows-arm64.msi" >SHA256SUMS
}

render() {
  run bash "$repo/apps/desktop/scripts/render-chocolatey-package.sh" "$@"
}

# has <file> <ERE>: a line of <file> matches, up to trailing space.
has() {
  grep -qE "^$2[[:space:]]*\$" "$1"
}

@test "the nuspec carries the version and links the release" {
  sums 1.2.3
  render 1.2.3 SHA256SUMS out
  [ "$status" -eq 0 ]
  has out/kubetail-desktop.nuspec '[[:space:]]*<id>kubetail-desktop</id>'
  has out/kubetail-desktop.nuspec '[[:space:]]*<version>1\.2\.3</version>'
  has out/kubetail-desktop.nuspec '[[:space:]]*<releaseNotes>https://github\.com/kubetail-org/kubetail/releases/tag/desktop%2Fv1\.2\.3</releaseNotes>'
}

@test "the install script downloads each architecture's MSI from the release with its checksum" {
  sums 1.2.3
  render 1.2.3 SHA256SUMS out
  [ "$status" -eq 0 ]
  url='https://github\.com/kubetail-org/kubetail/releases/download/desktop%2Fv1\.2\.3'
  has out/tools/chocolateyInstall.ps1 "[[:space:]]*\\\$url[[:space:]]+= '$url/kubetail-desktop-1\\.2\\.3-windows-arm64\\.msi'"
  has out/tools/chocolateyInstall.ps1 "[[:space:]]*\\\$checksum = '$arm64'"
  has out/tools/chocolateyInstall.ps1 "[[:space:]]*\\\$url[[:space:]]+= '$url/kubetail-desktop-1\\.2\\.3-windows-amd64\\.msi'"
  has out/tools/chocolateyInstall.ps1 "[[:space:]]*\\\$checksum = '$amd64'"
  has out/tools/chocolateyInstall.ps1 "\\\$version = '1\\.2\\.3'"
}

@test "RELEASE_URL replaces the release's download URL" {
  sums 1.2.3
  RELEASE_URL=http://127.0.0.1:8000 render 1.2.3 SHA256SUMS out
  [ "$status" -eq 0 ]
  has out/tools/chocolateyInstall.ps1 "[[:space:]]*\\\$url[[:space:]]+= 'http://127\\.0\\.0\\.1:8000/kubetail-desktop-1\\.2\\.3-windows-amd64\\.msi'"
}

@test "it reads a SHA256SUMS with CRLF endings and binary-mode names" {
  printf '%s *%s\r\n' \
    "$amd64" "kubetail-desktop-1.2.3-windows-amd64.msi" \
    "$arm64" "kubetail-desktop-1.2.3-windows-arm64.msi" >SHA256SUMS
  render 1.2.3 SHA256SUMS out
  [ "$status" -eq 0 ]
  has out/tools/chocolateyInstall.ps1 "[[:space:]]*\\\$checksum = '$amd64'"
}

@test "it copies the uninstall script" {
  sums 1.2.3
  render 1.2.3 SHA256SUMS out
  [ "$status" -eq 0 ]
  cmp out/tools/chocolateyUninstall.ps1 "$repo/.github/ci-config/chocolatey-desktop/tools/chocolateyUninstall.ps1"
}

@test "it expands every variable of the templates" {
  sums 1.2.3
  render 1.2.3 SHA256SUMS out
  [ "$status" -eq 0 ]
  run grep -l '\${' out/kubetail-desktop.nuspec out/tools/chocolateyInstall.ps1
  [ "$status" -eq 1 ]
}

@test "a version that is not a final fails" {
  sums 1.2.3
  for version in 1.2 v1.2.3 1.2.3-rc.1 1.2.3+build $'1.2.3\nmain'; do
    render "$version" SHA256SUMS out
    [ "$status" -eq 1 ]
    [[ "$output" == "not a desktop final: $version" ]]
  done
}

@test "a SHA256SUMS without an MSI of the version fails" {
  sums 1.2.4
  render 1.2.3 SHA256SUMS out
  [ "$status" -eq 1 ]
  [[ "$output" == "no SHA-256 of kubetail-desktop-1.2.3-windows-amd64.msi in SHA256SUMS" ]]
}

@test "a missing argument fails with the usage" {
  render 1.2.3 SHA256SUMS
  [ "$status" -ne 0 ]
  [[ "$output" == *"usage: render-chocolatey-package.sh <version> <SHA256SUMS> <out dir>"* ]]
}
