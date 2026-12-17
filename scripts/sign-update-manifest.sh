#!/usr/bin/env bash
# Signs a final's update manifest for the stable channel and writes its DSSE
# envelope, latest.json, to <out dir>. <product> is cli or desktop. The
# desktop's payload is its release's unsigned manifest,
# <release dir>/kubetail-desktop-<version>-update-manifest.json, with
# `channel` added; the CLI's names only the version and the channel. Each key
# of each signing pair signs it, and the envelope's keyid names each key by
# its id.
#
# Before it reads a key, it requires:
#   - <version> a final, and the desktop's manifest its version and exactly
#     the shape write-update-manifest.sh writes;
#   - the release vouched for by the release key pair: SHA512SUMS, .sig and
#     .p384.sig in <release dir> verify for <product>/v<version>, against
#     KUBETAIL_RELEASE_KEYS, and list the desktop's manifest
#     (verify-release-checksums.sh). The CLI's manifest names no release file,
#     so its statement alone is verified (verify-release-statement.sh).
#
# The signing pairs are the numbered slots whose two secrets are set:
# <PRODUCT>_UPDATE_MLDSA87_SIGNING_KEY_<n> and
# <PRODUCT>_UPDATE_ECDSAP384_SIGNING_KEY_<n>, signed in slot order, where
# <PRODUCT> is CLI or DESKTOP. A slot with one secret set fails, as do two
# slots sharing a key and a slot sharing a key with a pair of
# KUBETAIL_UPDATE_KEYS (by default the product's committed update-keys.json)
# without being that pair. At least one signing pair must be in
# KUBETAIL_UPDATE_KEYS, so a build from it can take the next update. A signing
# pair outside it reaches builds made when it was listed. Every check passes
# before the envelope is written.
#
# --throwaway-keys <dir>, for a dry run, reads no production key: it signs
# the manifest with the first of two throwaway pairs, and writes the throwaway
# update-keys.json listing both to <dir>. For the desktop it also signs
# SHA512SUMS in <release dir> again with a throwaway release key pair; the
# CLI's dry run verifies the release's own signatures.
#
#   bash scripts/sign-update-manifest.sh [--throwaway-keys <dir>] <cli|desktop> <release dir> <version> <out dir>
set -euo pipefail

scripts=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=scripts/lib/ml-dsa.sh
. "$scripts/lib/ml-dsa.sh"
# shellcheck source=scripts/lib/ecdsa.sh
. "$scripts/lib/ecdsa.sh"
# shellcheck source=scripts/lib/release-keys.sh
. "$scripts/lib/release-keys.sh"
# shellcheck source=scripts/lib/update-keys.sh
. "$scripts/lib/update-keys.sh"
# shellcheck source=scripts/lib/release-checksums.sh
. "$scripts/lib/release-checksums.sh"
# shellcheck source=scripts/lib/dsse.sh
. "$scripts/lib/dsse.sh"

throwaway=''
if [ "${1:-}" = --throwaway-keys ]; then
  throwaway=${2:?usage: --throwaway-keys <dir>}
  shift 2
fi
if [ $# -ne 4 ]; then
  echo "usage: sign-update-manifest.sh [--throwaway-keys <dir>] <cli|desktop> <release dir> <version> <out dir>" >&2
  exit 2
fi
product=$1 release=$2 version=$3 out=$4
case "$product" in
cli)
  payload_type=application/vnd.kubetail.cli-update.v1+json
  secret=CLI_UPDATE
  default_keys=$scripts/../cli/internal/updatecheck/update-keys.json
  ;;
desktop)
  payload_type=application/vnd.kubetail.desktop-update.v1+json
  secret=DESKTOP_UPDATE
  default_keys=$scripts/../apps/desktop/src-tauri/update-keys.json
  ;;
*)
  echo "not a product with update manifests: $product" >&2
  exit 2
  ;;
esac
tag=$product/v$version
manifest=$release/kubetail-desktop-$version-update-manifest.json
slot_pattern="^${secret}_(MLDSA87|ECDSAP384)_SIGNING_KEY_([1-9][0-9]*)\$"
keys=${KUBETAIL_UPDATE_KEYS:-$default_keys}
# A final as each product's semver parses one: no leading zeros.
if [[ ! "$version" =~ ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
  echo "the stable channel takes finals only, not $version" >&2
  exit 1
fi
ml_dsa_require_openssl

# The contract between every past release's manifest and this signer.
if [ "$product" = desktop ] && ! jq -e '
  def entry:
    type == "object"
    and keys == ["minisign_signature", "sha512", "size", "url"]
    and (.url | type == "string" and startswith("https://"))
    # Plain digits, as the app reads a u64: jq keeps 1e3 as written.
    and (.size | type == "number" and (tojson | test("\\A[1-9][0-9]*\\z")) and . <= 9007199254740991)
    and (.sha512 | type == "string" and test("\\A[0-9a-f]{128}\\z"))
    and (.minisign_signature | type == "string" and length > 0);
  type == "object"
  and keys == ["minisign_pubkey", "platforms", "version"]
  and (.version | type == "string")
  and (.minisign_pubkey | type == "string" and length > 0)
  and (.platforms | type == "object"
    and keys == ["darwin-aarch64", "darwin-x86_64", "windows-aarch64", "windows-x86_64"]
    and all(.[]; entry))' "$manifest" >/dev/null 2>&1; then
  echo "$manifest is not an unsigned update manifest" >&2
  exit 1
fi
# Compared in jq: $(...) would drop a trailing newline the payload keeps.
if [ "$product" = desktop ] && ! jq -e --arg version "$version" '.version == $version' "$manifest" >/dev/null; then
  echo "$manifest is version $(jq .version "$manifest"), not $version" >&2
  exit 1
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

if [ -n "$throwaway" ]; then
  mkdir "$tmp/throwaway"
  # A CLI dry run checks the release's own signatures, against the committed
  # release keys: that reads no secret, and a release the real run would
  # refuse fails the dry run too.
  if [ "$product" = desktop ]; then
    jq -n --argjson current "$(update_keys_throwaway_pair "$tmp/throwaway" release)" '{$current}' \
      >"$tmp/throwaway/release-keys.json"
    export KUBETAIL_RELEASE_KEYS="$tmp/throwaway/release-keys.json"
    RELEASE_MLDSA87_SIGNING_KEY=$(cat "$tmp/throwaway/release.ml_dsa_87.key")
    RELEASE_ECDSAP384_SIGNING_KEY=$(cat "$tmp/throwaway/release.ecdsa_p384.key")
    export RELEASE_MLDSA87_SIGNING_KEY RELEASE_ECDSAP384_SIGNING_KEY
    sums=$release/SHA512SUMS
    release_checksums_statement "$tag" SHA512SUMS "$sums" >"$tmp/throwaway/statement"
    bash "$scripts/sign-release.sh" "$tmp/throwaway/statement"
    cp "$tmp/throwaway/statement.sig" "$sums.sig"
    cp "$tmp/throwaway/statement.p384.sig" "$sums.p384.sig"
  fi

  mkdir -p "$throwaway"
  keys="$throwaway/update-keys.json"
  jq -n --argjson first "$(update_keys_throwaway_pair "$tmp/throwaway" pair-1)" \
    --argjson second "$(update_keys_throwaway_pair "$tmp/throwaway" pair-2)" \
    '{pairs: [$first, $second]}' >"$keys"
  for var in $(compgen -e); do
    if [[ "$var" =~ $slot_pattern ]]; then
      unset "$var"
    fi
  done
  export "${secret}_MLDSA87_SIGNING_KEY_1=$(cat "$tmp/throwaway/pair-1.ml_dsa_87.key")"
  export "${secret}_ECDSAP384_SIGNING_KEY_1=$(cat "$tmp/throwaway/pair-1.ecdsa_p384.key")"
fi
if [ "$product" = desktop ]; then
  bash "$scripts/verify-release-checksums.sh" "$tag" "$release" "$(basename "$manifest")" >/dev/null
else
  bash "$scripts/verify-release-statement.sh" "$tag" "$release" >/dev/null
fi

bash "$scripts/check-update-keys.sh" "$keys"
mkdir "$tmp/listed"
listed=$(update_keys_count "$keys")
for ((n = 1; n <= listed; n++)); do
  update_keys_pair "$keys" "$n" "$tmp/listed"
done

slots=$(
  for var in $(compgen -e); do
    if [[ "$var" =~ $slot_pattern ]]; then
      echo "${BASH_REMATCH[2]}"
    fi
  done | sort -nu
)

pairs=()
for slot in $slots; do
  ml=${secret}_MLDSA87_SIGNING_KEY_$slot ec=${secret}_ECDSAP384_SIGNING_KEY_$slot
  # A workflow passes an unset secret as an empty value.
  if [ -z "${!ml:-}" ] && [ -z "${!ec:-}" ]; then
    continue
  fi
  if [ -z "${!ml:-}" ] || [ -z "${!ec:-}" ]; then
    echo "slot $slot has one of its two secrets set" >&2
    exit 1
  fi
  (
    umask 077
    printf '%s\n' "${!ml}" >"$tmp/slot-$slot.ml_dsa_87.key"
    printf '%s\n' "${!ec}" >"$tmp/slot-$slot.ecdsa_p384.key"
  )
  update_keys_private_pair "$tmp/slot-$slot.ml_dsa_87.key" "$tmp/slot-$slot.ecdsa_p384.key" "$tmp" "slot-$slot"
  pairs+=("slot-$slot")
done
if [ ${#pairs[@]} -eq 0 ]; then
  echo "no slot has its two secrets set" >&2
  exit 1
fi

in_list=false
for ((a = 0; a < ${#pairs[@]}; a++)); do
  for ((b = a + 1; b < ${#pairs[@]}; b++)); do
    if update_keys_share "$tmp/${pairs[a]}" "$tmp/${pairs[b]}"; then
      echo "${pairs[a]} and ${pairs[b]} share a key" >&2
      exit 1
    fi
  done
  for ((n = 1; n <= listed; n++)); do
    if update_keys_same "$tmp/${pairs[a]}" "$tmp/listed/pair-$n"; then
      in_list=true
    elif update_keys_share "$tmp/${pairs[a]}" "$tmp/listed/pair-$n"; then
      echo "${pairs[a]} shares a key with pair $n of $keys without being that pair" >&2
      exit 1
    fi
  done
done
if [ "$in_list" != true ]; then
  echo "no signing pair is in $keys, so builds from it would take no later update" >&2
  exit 1
fi

payload="$tmp/payload"
if [ "$product" = desktop ]; then
  jq -cj '. + {channel: "stable"}' "$manifest" >"$payload"
else
  jq -ncj --arg version "$version" '{version: $version, channel: "stable"}' >"$payload"
fi
signed="$tmp/signed"
dsse_pae "$payload_type" "$payload" >"$signed"
signatures=()
for pair in "${pairs[@]}"; do
  ml_dsa_sign "$tmp/$pair.ml_dsa_87.key" "$signed" "$tmp/$pair.ml_dsa_87.pem"
  ecdsa_sign "$tmp/$pair.ecdsa_p384.key" "$signed" "$tmp/$pair.ecdsa_p384.pem"
  mv "$signed.sig" "$tmp/$pair.sig"
  mv "$signed.p384.sig" "$tmp/$pair.p384.sig"
  signatures+=(
    "$(update_keys_key_id "$tmp/$pair.ml_dsa_87.pem")" "$tmp/$pair.sig"
    "$(update_keys_key_id "$tmp/$pair.ecdsa_p384.pem")" "$tmp/$pair.p384.sig"
  )
done
dsse_envelope "$payload_type" "$payload" "${signatures[@]}" >"$tmp/latest.json"
# A client rejects an envelope whose ML-DSA-87 signature is cut short, so each
# is decoded back out of the envelope and its length checked. jq and openssl
# each read a file: a native Windows openssl can lose the end of a long
# string that jq pipes to it.
for ((a = 0; a < ${#pairs[@]}; a++)); do
  jq -j --argjson at $((a * 2)) '.signatures[$at].sig' "$tmp/latest.json" >"$tmp/check.b64"
  openssl base64 -d -A -in "$tmp/check.b64" -out "$tmp/check.sig"
  bytes=$(wc -c <"$tmp/check.sig" | tr -d ' ')
  if [ "$bytes" -ne "$ML_DSA_87_SIGNATURE_LENGTH" ]; then
    echo "the envelope's ML-DSA-87 signature by ${pairs[a]} is $bytes bytes, not $ML_DSA_87_SIGNATURE_LENGTH" >&2
    exit 1
  fi
done

mkdir -p "$out"
cp "$tmp/latest.json" "$out/"
