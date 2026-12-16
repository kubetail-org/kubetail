#!/usr/bin/env bats

setup() {
  dir=$BATS_TEST_TMPDIR/release
  mkdir "$dir"
  script="$(dirname "$BATS_TEST_FILENAME")/write-update-manifest.sh"
  # A cargo-tauri that writes recognizable keys and signatures, and logs where
  # it wrote the private key.
  export CARGO_TAURI=$BATS_TEST_TMPDIR/cargo-tauri
  export STUB_LOG=$BATS_TEST_TMPDIR/stub.log
  cat >"$CARGO_TAURI" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
case "$1 $2" in
"signer generate")
  key=${*: -1}
  echo private >"$key"
  printf 'PUBKEY' >"$key.pub"
  echo "$key" >>"$STUB_LOG"
  ;;
"signer sign")
  version='' file=${*: -1}
  shift 2
  while [ $# -gt 1 ]; do
    [ "$1" = --app-version ] && version=$2
    shift
  done
  printf 'SIG(%s,%s)' "$(basename "$file")" "$version" >"$file.sig"
  ;;
*) exit 1 ;;
esac
STUB
  chmod +x "$CARGO_TAURI"
  printf 'app' >"$dir/kubetail-desktop-1.2.3-darwin-universal.app.tar.gz"
  printf 'amd64 msi' >"$dir/kubetail-desktop-1.2.3-windows-amd64.msi"
  printf 'arm64 msi!' >"$dir/kubetail-desktop-1.2.3-windows-arm64.msi"
  manifest=$dir/kubetail-desktop-1.2.3-update-manifest.json
}

@test "write_update_manifest_names_each_bundles_size_and_sha512" {
  run bash "$script" 1.2.3 "$dir"
  [ "$status" -eq 0 ]

  [ "$(jq -r .version "$manifest")" = 1.2.3 ]
  [ "$(jq -r .minisign_pubkey "$manifest")" = PUBKEY ]
  [ "$(jq -c '.platforms | keys' "$manifest")" = '["darwin-aarch64","darwin-x86_64","windows-aarch64","windows-x86_64"]' ]
  for target in darwin-aarch64:darwin-universal.app.tar.gz darwin-x86_64:darwin-universal.app.tar.gz \
    windows-x86_64:windows-amd64.msi windows-aarch64:windows-arm64.msi; do
    file=kubetail-desktop-1.2.3-${target#*:}
    entry=$(jq -c --arg t "${target%%:*}" '.platforms[$t]' "$manifest")
    [ "$(jq -r .url <<<"$entry")" = "https://github.com/kubetail-org/kubetail/releases/download/desktop/v1.2.3/$file" ]
    [ "$(jq -r .size <<<"$entry")" = "$(wc -c <"$dir/$file" | tr -d ' ')" ]
    [ "$(jq -r .sha512 <<<"$entry")" = "$(openssl dgst -sha512 -r <"$dir/$file" | cut -d' ' -f1)" ]
    [ "$(jq -r .minisign_signature <<<"$entry")" = "SIG($file,1.2.3)" ]
  done
}

@test "write_update_manifest leaves no minisign private key and no signature file" {
  run bash "$script" 1.2.3 "$dir"
  [ "$status" -eq 0 ]
  key=$(cat "$STUB_LOG")
  [ -n "$key" ]
  [ ! -e "$key" ]
  [ ! -e "$(dirname "$key")" ]
  [ "$(cd "$dir" && ls | wc -l | tr -d ' ')" = 4 ]
  run bash -c 'ls "$1" | grep -q "\.sig$"' _ "$dir"
  [ "$status" -eq 1 ]
}

@test "a missing bundle fails before anything is signed" {
  rm "$dir/kubetail-desktop-1.2.3-windows-arm64.msi"
  run bash "$script" 1.2.3 "$dir"
  [ "$status" -eq 1 ]
  [[ "$output" == *"has no kubetail-desktop-1.2.3-windows-arm64.msi"* ]]
  [ ! -e "$STUB_LOG" ]
  [ ! -e "$manifest" ]
}

@test "a version that is not one fails" {
  run bash "$script" '1.2.3/../x' "$dir"
  [ "$status" -eq 1 ]
  [[ "$output" == *"not a desktop version"* ]]
}
