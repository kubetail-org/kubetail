#!/usr/bin/env bats

setup() {
  dir="$BATS_TEST_TMPDIR/assets"
  mkdir "$dir"
  script="$(dirname "$BATS_TEST_FILENAME")/check-desktop-release-files.sh"
  for name in \
    kubetail-desktop-1.2.3-linux-amd64.deb kubetail-desktop-1.2.3-linux-arm64.deb \
    kubetail-desktop-1.2.3-linux-amd64.rpm kubetail-desktop-1.2.3-linux-arm64.rpm \
    kubetail-desktop-1.2.3-darwin-universal.dmg kubetail-desktop-1.2.3-darwin-universal.app.tar.gz \
    kubetail-desktop-1.2.3-windows-amd64.msi kubetail-desktop-1.2.3-windows-arm64.msi \
    kubetail-desktop-1.2.3.cdx.json kubetail-desktop-1.2.3-vendored.tar.gz \
    kubetail-desktop-1.2.3-updater-manifest.json \
    SHA256SUMS SHA256SUMS.sig SHA256SUMS.p384.sig SHA256SUMS.asc SHA512SUMS SHA512SUMS.sig SHA512SUMS.p384.sig SHA512SUMS.asc; do
    touch "$dir/$name"
  done
}

check() {
  run bash "$script" 1.2.3 "$dir"
}

@test "check_desktop_release_files_accepts_a_full_release" {
  check
  [ "$status" -eq 0 ]
}

@test "a missing signature fails" {
  rm "$dir/SHA512SUMS.asc"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"< SHA512SUMS.asc"* ]]
}

@test "a missing manifest fails" {
  rm "$dir/kubetail-desktop-1.2.3-updater-manifest.json"
  check
  [ "$status" -eq 1 ]
}

@test "a signed envelope fails: only publication signs one" {
  touch "$dir/latest-0123456789ABCDEF.json"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"> latest-0123456789ABCDEF.json"* ]]
}

@test "an extra file fails" {
  touch "$dir/notes.txt"
  check
  [ "$status" -eq 1 ]
  [[ "$output" == *"> notes.txt"* ]]
}

@test "a file of another version fails" {
  mv "$dir/kubetail-desktop-1.2.3-linux-amd64.deb" "$dir/kubetail-desktop-1.2.4-linux-amd64.deb"
  check
  [ "$status" -eq 1 ]
}
