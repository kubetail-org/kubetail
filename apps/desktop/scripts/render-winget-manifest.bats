#!/usr/bin/env bats

# A copy of the script in a scratch repo, with the real templates and a
# tauri.conf.json that holds only the upgrade code. The templates' lines are
# matched up to trailing space, since a Windows checkout may give them CRLF
# endings.
setup() {
  command -v envsubst >/dev/null || skip "needs envsubst"
  command -v jq >/dev/null || skip "needs jq"
  scripts="$(dirname "$BATS_TEST_FILENAME")"
  repo="$BATS_TEST_TMPDIR/repo"
  mkdir -p "$repo/apps/desktop/scripts" "$repo/apps/desktop/src-tauri" "$repo/.github/ci-config"
  cp "$scripts/render-winget-manifest.sh" "$repo/apps/desktop/scripts/"
  cp -R "$scripts/../../../.github/ci-config/winget-desktop" "$repo/.github/ci-config/"
  config '{"bundle":{"windows":{"wix":{"upgradeCode":"48697836-5fe4-57f7-b31a-290a377947ca"}}}}'
  cd "$BATS_TEST_TMPDIR"
  amd64=$(printf 'a%.0s' {1..64})
  arm64=$(printf 'b%.0s' {1..64})
  sums 1.2.3
}

config() {
  printf '%s\n' "$1" >"$repo/apps/desktop/src-tauri/tauri.conf.json"
}

# sums <version>: writes SHA256SUMS with both MSIs of <version> and a file of
# another name.
sums() {
  {
    echo "$amd64  kubetail-desktop-$1-windows-amd64.msi"
    echo "$arm64 *kubetail-desktop-$1-windows-arm64.msi"
    echo "$(printf 'c%.0s' {1..64})  kubetail-desktop-$1-linux-amd64.deb"
  } >SHA256SUMS
}

render() {
  run bash "$repo/apps/desktop/scripts/render-winget-manifest.sh" "$@"
}

# has <manifest> <ERE>: a line of the rendered manifest matches, up to trailing space.
has() {
  grep -qE "^$2[[:space:]]*\$" "out/Kubetail.KubetailDesktop$1.yaml"
}

@test "a final renders the three manifests at its version" {
  render 1.2.3 SHA256SUMS out
  [ "$status" -eq 0 ]
  for manifest in "" .locale.en-US .installer; do
    has "$manifest" 'PackageIdentifier: Kubetail\.KubetailDesktop'
    has "$manifest" 'PackageVersion: 1\.2\.3'
  done
}

@test "each architecture installs its own MSI, checked against SHA256SUMS" {
  render 1.2.3 SHA256SUMS out
  [ "$status" -eq 0 ]
  base='https://github\.com/kubetail-org/kubetail/releases/download/desktop%2Fv1\.2\.3'
  has .installer "    InstallerUrl: $base/kubetail-desktop-1\.2\.3-windows-amd64\.msi"
  has .installer "    InstallerSha256: $amd64"
  has .installer "    InstallerUrl: $base/kubetail-desktop-1\.2\.3-windows-arm64\.msi"
  has .installer "    InstallerSha256: $arm64"
}

@test "WinGet finds the install by tauri.conf.json's upgrade code" {
  render 1.2.3 SHA256SUMS out
  [ "$status" -eq 0 ]
  has .installer '    UpgradeCode: "\{48697836-5FE4-57F7-B31A-290A377947CA\}"'
}

@test "the daily check's 0.0.0-g<sha> renders its version" {
  version=0.0.0-g0123456789ab
  sums "$version"
  render "$version" SHA256SUMS out
  [ "$status" -eq 0 ]
  has "" "PackageVersion: $version"
}

@test "an rc or any other version fails" {
  for version in 1.2.3-rc.1 0.0.0-g0123 0.0.0-g0123456789AB 1.2.3-g0123456789ab \
    1.2 v1.2.3 $'1.2.3\nmain'; do
    render "$version" SHA256SUMS out
    [ "$status" -eq 1 ]
    [[ "$output" == "not a desktop final or 0.0.0-g<sha>: $version" ]]
  done
}

@test "SHA256SUMS without an MSI of the version fails" {
  render 1.2.4 SHA256SUMS out
  [ "$status" -eq 1 ]
  [[ "$output" == "no SHA-256 of kubetail-desktop-1.2.4-windows-amd64.msi in SHA256SUMS" ]]
}

@test "a tauri.conf.json with no upgrade code fails" {
  config '{"bundle":{}}'
  render 1.2.3 SHA256SUMS out
  [ "$status" -eq 1 ]
  [[ "$output" == "no upgrade code in tauri.conf.json's bundle.windows.wix" ]]
}

@test "a missing out dir fails with the usage" {
  render 1.2.3 SHA256SUMS
  [ "$status" -ne 0 ]
  [[ "$output" == *"usage: render-winget-manifest.sh <version> <SHA256SUMS> <out dir>"* ]]
}
