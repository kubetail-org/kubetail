#!/usr/bin/env bash
# Writes the updater tests' fixtures: the public halves of three
# throwaway pairs (current, standby and third), whose private halves are
# deleted once they have signed, a bundle with its throwaway minisign key
# and signature, and DSSE envelopes signed by `openssl pkeyutl` and written by
# scripts/lib/dsse.sh, as scripts/sign-update-manifest.sh signs them, so the
# tests prove OpenSSL's signatures verify in aws-lc-rs. Some envelopes carry
# what the signer refuses to sign. Needs OpenSSL 3.5 and a cargo-tauri,
# CARGO_TAURI: the npm package's `tauri` will do.
#
#   CARGO_TAURI=<path> bash src/updater/testdata/make-fixtures.sh
set -euo pipefail

cd "$(dirname "$0")"
# shellcheck source=scripts/lib/dsse.sh
. ../../../../../../scripts/lib/dsse.sh
rm -f -- *.der *.json bundle bundle.sig minisign.pub

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# key_id <DER>: a key's id, the SHA-256 of its DER.
key_id() {
  openssl dgst -sha256 -r <"$1" | cut -c1-64
}

desktop_type=application/vnd.kubetail.desktop-update.v1+json

for pair in current standby third; do
  openssl genpkey -algorithm ML-DSA-87 -out "$tmp/$pair.ml_dsa_87.pem"
  openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-384 -pkeyopt ec_param_enc:named_curve \
    -out "$tmp/$pair.ecdsa_p384.pem"
  for alg in ml_dsa_87 ecdsa_p384; do
    openssl pkey -in "$tmp/$pair.$alg.pem" -pubout -outform DER -out "$pair.$alg.der"
  done
done

# The bundle every manifest names, signed by a throwaway minisign key for 1.2.0.
printf 'a kubetail-desktop bundle' >bundle
"$CARGO_TAURI" signer generate --ci --password '' --write-keys "$tmp/minisign.key" >/dev/null
"$CARGO_TAURI" signer sign --private-key-path "$tmp/minisign.key" --password '' --app-version 1.2.0 bundle >/dev/null
cp "$tmp/minisign.key.pub" minisign.pub

# manifest <version> [<jq filter>]: the payload of a manifest, changed by the
# filter.
manifest() {
  local entry
  entry=$(jq -n --arg sha512 "$(openssl dgst -sha512 -r <bundle | cut -d' ' -f1)" \
    --argjson size "$(wc -c <bundle | tr -d ' ')" --rawfile sig bundle.sig \
    '{url: "https://example.invalid/bundle", $size, $sha512, minisign_signature: $sig}')
  jq -n --arg v "$1" --rawfile pubkey minisign.pub --argjson e "$entry" \
    '{version: $v, minisign_pubkey: $pubkey,
      platforms: {"darwin-aarch64": $e, "darwin-x86_64": $e, "windows-x86_64": $e, "windows-aarch64": $e},
      channel: "stable"}' |
    jq -cj "${2:-.}"
}

# envelope <out> <signing pair> [<payload type>]: signs stdin, the payload,
# with both keys of the pair, in an envelope of the type, by default the
# desktop's.
envelope() {
  local type=${3:-$desktop_type}
  cat >"$tmp/payload"
  dsse_pae "$type" "$tmp/payload" >"$tmp/signed"
  openssl pkeyutl -sign -rawin -inkey "$tmp/$2.ml_dsa_87.pem" -in "$tmp/signed" -out "$tmp/ml"
  openssl pkeyutl -sign -rawin -digest sha384 -inkey "$tmp/$2.ecdsa_p384.pem" -in "$tmp/signed" -out "$tmp/ec"
  dsse_envelope "$type" "$tmp/payload" \
    "$(key_id "$2.ml_dsa_87.der")" "$tmp/ml" "$(key_id "$2.ecdsa_p384.der")" "$tmp/ec" >"$1"
}

manifest 1.2.0 | envelope current-1.2.0.json current
manifest 1.3.0 | envelope current-1.3.0.json current
manifest 1.2.0 | envelope standby-1.2.0.json standby
manifest 1.2.0 | envelope third-1.2.0.json third
manifest 0.3.0-rc.1 | envelope current-prerelease.json current
manifest 1.2.0 '.channel = "beta"' | envelope current-beta.json current
manifest 1.2.0 'del(.platforms["windows-x86_64"], .platforms["windows-aarch64"])' |
  envelope current-macos-only.json current
printf 'not json' | envelope current-not-json.json current
manifest 1.2.0 | envelope current-cli.json current application/vnd.kubetail.cli-update.v1+json
manifest 1.2.0 | envelope current-v2.json current application/vnd.kubetail.desktop-update.v2+json
manifest 1.2.0 | envelope current-type-with-parameter.json current "$desktop_type; charset=utf-8"
