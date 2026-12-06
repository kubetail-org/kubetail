#!/usr/bin/env bash
# Writes a desktop release's unsigned updater manifest,
# <dir>/kubetail-desktop-<version>-updater-manifest.json: each update bundle's
# URL, size and SHA-512, and a minisign signature by a throwaway key made here,
# whose public half it names. The private key is deleted when the script ends.
# Publication signs the manifest with the updater pairs
# (sign-updater-manifest.sh); the minisign signature is no part of the trust,
# only what tauri-plugin-updater's install demands.
#
# <dir> holds kubetail-desktop-<version>-darwin-universal.app.tar.gz and the
# signed kubetail-desktop-<version>-windows-{amd64,arm64}.msi.
#
# The signer is the Tauri CLI's prebuilt cargo-tauri, checked against its
# SHA-256; CARGO_TAURI names another, for the tests.
#
#   bash scripts/write-updater-manifest.sh <version> <dir>
set -euo pipefail

if [ $# -ne 2 ]; then
  echo "usage: write-updater-manifest.sh <version> <dir>" >&2
  exit 2
fi
version=$1 dir=$2
if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "not a desktop version: $version" >&2
  exit 1
fi
repo=https://github.com/kubetail-org/kubetail

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

cargo_tauri=${CARGO_TAURI:-}
if [ -z "$cargo_tauri" ]; then
  # The Tauri CLI version pnpm-lock.yaml resolves.
  tauri_cli=2.12.4
  case "$(uname -s)/$(uname -m)" in
  Linux/x86_64)
    target=x86_64-unknown-linux-gnu
    digest=820ae3c7580ca637cad15f65638960ee2a96e5a491e224691c86d6f25e6c9e8a
    ;;
  Linux/aarch64)
    target=aarch64-unknown-linux-gnu
    digest=4f601b9f462c3d3d10ce67b6ae963f099f6a5a3253920dae95a253abd558d723
    ;;
  *)
    echo "no pinned cargo-tauri for $(uname -s)/$(uname -m)" >&2
    exit 1
    ;;
  esac
  curl -fsSL --retry 3 --retry-all-errors -o "$tmp/cargo-tauri.tgz" \
    "https://github.com/tauri-apps/tauri/releases/download/tauri-cli-v$tauri_cli/cargo-tauri-$target.tgz"
  echo "$digest  $tmp/cargo-tauri.tgz" | sha256sum -c --quiet -
  tar -xzf "$tmp/cargo-tauri.tgz" -C "$tmp" cargo-tauri
  cargo_tauri=$tmp/cargo-tauri
fi

# The plugin's targets, each with the file it installs.
targets=(
  "darwin-aarch64 kubetail-desktop-$version-darwin-universal.app.tar.gz"
  "darwin-x86_64 kubetail-desktop-$version-darwin-universal.app.tar.gz"
  "windows-x86_64 kubetail-desktop-$version-windows-amd64.msi"
  "windows-aarch64 kubetail-desktop-$version-windows-arm64.msi"
)
for entry in "${targets[@]}"; do
  file=${entry#* }
  [ -f "$dir/$file" ] || {
    echo "$dir has no $file" >&2
    exit 1
  }
done

# No password: the key lives only in $tmp, for this run.
"$cargo_tauri" signer generate --ci --password '' --write-keys "$tmp/minisign.key" >/dev/null

platforms='{}'
for entry in "${targets[@]}"; do
  target=${entry%% *} file=${entry#* }
  "$cargo_tauri" signer sign --private-key-path "$tmp/minisign.key" --password '' \
    --app-version "$version" "$dir/$file" >/dev/null
  mv "$dir/$file.sig" "$tmp/bundle.sig"
  size=$(wc -c <"$dir/$file" | tr -d ' ')
  sha512=$(openssl dgst -sha512 -r <"$dir/$file" | cut -d' ' -f1)
  # The tag's slash stays as it is: GitHub serves desktop/v<version> under it.
  platforms=$(jq -c --arg t "$target" --arg u "$repo/releases/download/desktop/v$version/$file" \
    --argjson size "$size" --arg sha512 "$sha512" --rawfile sig "$tmp/bundle.sig" \
    '.[$t] = {url: $u, size: $size, sha512: $sha512, minisign_signature: $sig}' <<<"$platforms")
done

jq -n --arg v "$version" --rawfile pubkey "$tmp/minisign.key.pub" --argjson p "$platforms" \
  '{version: $v, minisign_pubkey: $pubkey, platforms: $p}' \
  >"$dir/kubetail-desktop-$version-updater-manifest.json"
