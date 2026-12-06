#!/usr/bin/env bash
# Writes the updater tests' fixtures: the public halves and ids of three
# throwaway pairs (current, standby and third), whose private halves are
# deleted once they have signed, a bundle with its throwaway minisign key
# and signature, and envelopes signed by `openssl pkeyutl` as
# scripts/sign-updater-manifest.sh signs them, so the tests prove OpenSSL's
# signatures verify in aws-lc-rs. Some envelopes carry what the signer refuses
# to sign. Needs OpenSSL 3.5 and a cargo-tauri, CARGO_TAURI.
#
#   CARGO_TAURI=<path> bash src/updater/testdata/make-fixtures.sh
set -euo pipefail

cd "$(dirname "$0")"
rm -f -- *.der *.id *.json bundle bundle.sig minisign.pub

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# The id of a pair: the first 8 bytes of the SHA-512 of its ML-DSA-87 key's DER.
id() {
  cat "$1.id"
}

for pair in current standby third; do
  openssl genpkey -algorithm ML-DSA-87 -out "$tmp/$pair.ml_dsa_87.pem"
  openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-384 -pkeyopt ec_param_enc:named_curve \
    -out "$tmp/$pair.ecdsa_p384.pem"
  for alg in ml_dsa_87 ecdsa_p384; do
    openssl pkey -in "$tmp/$pair.$alg.pem" -pubout -outform DER -out "$pair.$alg.der"
  done
  openssl dgst -sha512 -r <"$pair.ml_dsa_87.der" | cut -c1-16 | tr a-f A-F | tr -d '\n' >"$pair.id"
done

# The bundle every manifest names, signed by a throwaway minisign key for 1.2.0.
printf 'a kubetail-desktop bundle' >bundle
"$CARGO_TAURI" signer generate --ci --password '' --write-keys "$tmp/minisign.key" >/dev/null
"$CARGO_TAURI" signer sign --private-key-path "$tmp/minisign.key" --password '' --app-version 1.2.0 bundle >/dev/null
cp "$tmp/minisign.key.pub" minisign.pub

# manifest <version> [<jq filter>]: the signed bytes of a manifest for the
# current pair, changed by the filter.
manifest() {
  local entry
  entry=$(jq -n --arg sha512 "$(openssl dgst -sha512 -r <bundle | cut -d' ' -f1)" \
    --argjson size "$(wc -c <bundle | tr -d ' ')" --rawfile sig bundle.sig \
    '{url: "https://example.invalid/bundle", $size, $sha512, minisign_signature: $sig}')
  jq -n --arg v "$1" --rawfile pubkey minisign.pub --argjson e "$entry" \
    --arg id "$(id current)" \
    '{version: $v, minisign_pubkey: $pubkey,
      platforms: {"darwin-aarch64": $e, "darwin-x86_64": $e, "windows-x86_64": $e, "windows-aarch64": $e},
      format: "kubetail-desktop-update/1", channel: "stable", key_id: $id}' |
    jq -cj "${2:-.}"
}

# envelope <out> <signing pair>: signs stdin with both keys of the pair.
envelope() {
  cat >"$tmp/signed"
  openssl pkeyutl -sign -rawin -inkey "$tmp/$2.ml_dsa_87.pem" -in "$tmp/signed" -out "$tmp/ml"
  openssl pkeyutl -sign -rawin -digest sha384 -inkey "$tmp/$2.ecdsa_p384.pem" -in "$tmp/signed" -out "$tmp/ec"
  jq -n --arg m "$(openssl base64 -A <"$tmp/signed")" --arg ml "$(openssl base64 -A <"$tmp/ml")" \
    --arg ec "$(openssl base64 -A <"$tmp/ec")" \
    '{manifest: $m, ml_dsa_87_signature: $ml, ecdsa_p384_signature: $ec}' >"$1"
}

standby_id=$(id standby)
manifest 1.2.0 | envelope current-1.2.0.json current
manifest 1.3.0 | envelope current-1.3.0.json current
manifest 1.2.0 ".key_id = \"$standby_id\"" | envelope standby-1.2.0.json standby
manifest 1.2.0 | envelope standby-naming-current.json standby
manifest 1.2.0 | envelope third-naming-current.json third
manifest 0.3.0-rc.1 | envelope current-prerelease.json current
manifest 1.2.0 '.channel = "beta"' | envelope current-beta.json current
manifest 1.2.0 '.format = "kubetail-desktop-update/2"' | envelope current-format-2.json current
manifest 1.2.0 'del(.platforms["windows-x86_64"], .platforms["windows-aarch64"])' |
  envelope current-macos-only.json current
printf 'not json' | envelope current-not-json.json current
