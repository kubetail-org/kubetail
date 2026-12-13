#!/usr/bin/env bash
# Writes the update verifiers' fixtures, the desktop's here and the CLI's in
# cli/internal/updatecheck/testdata: the public halves of three
# throwaway pairs (first, second and third), whose private halves are
# deleted once they have signed, a bundle with its throwaway minisign key
# and signature, and DSSE envelopes signed by `openssl pkeyutl` and written by
# scripts/lib/dsse.sh, as scripts/sign-update-manifest.sh signs them, so the
# tests prove OpenSSL's signatures verify in aws-lc-rs and in Go. Some
# envelopes carry what the signer refuses to sign. Needs OpenSSL 3.5 and a
# cargo-tauri, CARGO_TAURI: the npm package's `tauri` will do.
#
#   CARGO_TAURI=<path> bash src/updater/testdata/make-fixtures.sh
set -euo pipefail

cd "$(dirname "$0")"
# shellcheck source=scripts/lib/dsse.sh
. ../../../../../../scripts/lib/dsse.sh
cli=../../../../../../cli/internal/updatecheck/testdata
rm -f -- *.der *.json bundle bundle.sig minisign.pub "$cli"/*.der "$cli"/*.json

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# key_id <DER>: a key's id, the SHA-256 of its DER.
key_id() {
  openssl dgst -sha256 -r <"$1" | cut -c1-64
}

desktop_type=application/vnd.kubetail.desktop-update.v1+json
cli_type=application/vnd.kubetail.cli-update.v1+json

for pair in first second third; do
  openssl genpkey -algorithm ML-DSA-87 -out "$tmp/$pair.ml_dsa_87.pem"
  openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-384 -pkeyopt ec_param_enc:named_curve \
    -out "$tmp/$pair.ecdsa_p384.pem"
  for alg in ml_dsa_87 ecdsa_p384; do
    openssl pkey -in "$tmp/$pair.$alg.pem" -pubout -outform DER -out "$pair.$alg.der"
    cp "$pair.$alg.der" "$cli/"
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

manifest 1.2.0 | envelope first-1.2.0.json first
manifest 1.3.0 | envelope first-1.3.0.json first
manifest 1.2.0 | envelope second-1.2.0.json second
manifest 1.2.0 | envelope third-1.2.0.json third
manifest 0.3.0-rc.1 | envelope first-prerelease.json first
manifest 1.2.0 '.channel = "beta"' | envelope first-beta.json first
manifest 1.2.0 'del(.platforms["windows-x86_64"], .platforms["windows-aarch64"])' |
  envelope first-macos-only.json first
printf 'not json' | envelope first-not-json.json first
manifest 1.2.0 | envelope first-cli.json first "$cli_type"
manifest 1.2.0 | envelope first-v2.json first application/vnd.kubetail.desktop-update.v2+json
manifest 1.2.0 | envelope first-type-with-parameter.json first "$desktop_type; charset=utf-8"

# as_arrays <envelope> <dir>: the envelope, signed, written as an array of its
# fields, and with each signature as one, which both verifiers refuse.
as_arrays() {
  jq -c '[.payload, .payloadType, .signatures]' "$2/$1" >"$2/first-array.json"
  jq -c '.signatures |= map([.keyid, .sig])' "$2/$1" >"$2/first-signature-array.json"
}
as_arrays first-1.2.0.json .

# cli_manifest <version> [<jq filter>]: the payload of a CLI manifest, changed
# by the filter.
cli_manifest() {
  jq -n --arg v "$1" '{version: $v, channel: "stable"}' | jq -cj "${2:-.}"
}

# cli_envelope <out> <signing pair> [<payload type>]: envelope, into the
# CLI's fixtures, with the CLI's payload type by default.
cli_envelope() {
  envelope "$cli/$1" "$2" "${3:-$cli_type}"
}

for pair in first second third; do
  cli_manifest 0.13.0 | cli_envelope "$pair-0.13.0.json" "$pair"
done
cli_manifest 0.13.0-rc.1 | cli_envelope first-prerelease.json first
cli_manifest 0.13.0+build.1 | cli_envelope first-build.json first
cli_manifest v0.13.0 | cli_envelope first-v-prefix.json first
cli_manifest 0.13.0 '.channel = "beta"' | cli_envelope first-beta.json first
printf 'not json' | cli_envelope first-not-json.json first
manifest 1.2.0 | cli_envelope first-desktop.json first "$desktop_type"
cli_manifest 0.13.0 | cli_envelope first-v2.json first application/vnd.kubetail.cli-update.v2+json
cli_manifest 0.13.0 | cli_envelope first-type-with-parameter.json first "$cli_type; charset=utf-8"
# Fields jq cannot write: a repeated one, and one in another case.
printf '{"version":"0.13.0","channel":"stable","version":"9.0.0"}' |
  cli_envelope first-repeated-version.json first
printf '{"Version":"0.13.0","channel":"stable"}' | cli_envelope first-version-in-another-case.json first
as_arrays first-0.13.0.json "$cli"
