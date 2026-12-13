#!/usr/bin/env bash
# Signs a desktop final's unsigned update manifest for the stable channel and
# writes its DSSE envelope, latest.json, to <out dir>. The payload is the
# manifest with `channel` added; each key of each signing pair signs it, and
# the envelope's keyid names each key by its id.
#
# Before it reads a key, it requires:
#   - <version> a final, the manifest's version, and the manifest exactly the
#     shape write-update-manifest.sh writes;
#   - the manifest vouched for by the release key pair: SHA512SUMS, .sig and
#     .p384.sig beside it verify for desktop/v<version>
#     (verify-release-checksums.sh, against KUBETAIL_RELEASE_KEYS).
#
# The signing pairs are the numbered slots whose two secrets are set:
# DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_<n> and
# DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_<n>, signed in slot order. A slot with
# one secret set fails, as do two slots sharing a key and a slot sharing a key
# with a pair of KUBETAIL_UPDATE_KEYS (by default the committed
# update-keys.json) without being that pair. At least one signing pair must be
# in KUBETAIL_UPDATE_KEYS, so an app built from it can take the next update. A
# signing pair outside it reaches apps built when it was listed. Every check
# passes before the envelope is written.
#
# --throwaway-keys <dir>, for a dry run, reads no production key: it signs
# SHA512SUMS beside the manifest again with a throwaway release key pair, and
# the manifest with the first of two throwaway pairs, and writes the throwaway
# update-keys.json listing both to <dir>.
#
#   bash scripts/sign-update-manifest.sh [--throwaway-keys <dir>] <manifest> <version> <out dir>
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

payload_type=application/vnd.kubetail.desktop-update.v1+json
slot_pattern='^DESKTOP_UPDATE_(MLDSA87|ECDSAP384)_SIGNING_KEY_([1-9][0-9]*)$'

throwaway=''
if [ "${1:-}" = --throwaway-keys ]; then
  throwaway=${2:?usage: --throwaway-keys <dir>}
  shift 2
fi
if [ $# -ne 3 ]; then
  echo "usage: sign-update-manifest.sh [--throwaway-keys <dir>] <manifest> <version> <out dir>" >&2
  exit 2
fi
manifest=$1 version=$2 out=$3
keys=${KUBETAIL_UPDATE_KEYS:-$scripts/../apps/desktop/src-tauri/update-keys.json}
# A final as the app's semver parses one: no leading zeros.
if [[ ! "$version" =~ ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
  echo "the stable channel takes finals only, not $version" >&2
  exit 1
fi
ml_dsa_require_openssl

# The contract between every past release's manifest and this signer.
if ! jq -e '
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
if ! jq -e --arg version "$version" '.version == $version' "$manifest" >/dev/null; then
  echo "$manifest is version $(jq .version "$manifest"), not $version" >&2
  exit 1
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

if [ -n "$throwaway" ]; then
  mkdir "$tmp/throwaway"
  jq -n --argjson current "$(update_keys_throwaway_pair "$tmp/throwaway" release)" '{$current}' \
    >"$tmp/throwaway/release-keys.json"
  export KUBETAIL_RELEASE_KEYS="$tmp/throwaway/release-keys.json"
  RELEASE_MLDSA87_SIGNING_KEY=$(cat "$tmp/throwaway/release.ml_dsa_87.key")
  RELEASE_ECDSAP384_SIGNING_KEY=$(cat "$tmp/throwaway/release.ecdsa_p384.key")
  export RELEASE_MLDSA87_SIGNING_KEY RELEASE_ECDSAP384_SIGNING_KEY
  sums="$(dirname "$manifest")/SHA512SUMS"
  release_checksums_statement "desktop/v$version" SHA512SUMS "$sums" >"$tmp/throwaway/statement"
  bash "$scripts/sign-release.sh" "$tmp/throwaway/statement"
  cp "$tmp/throwaway/statement.sig" "$sums.sig"
  cp "$tmp/throwaway/statement.p384.sig" "$sums.p384.sig"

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
  DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_1=$(cat "$tmp/throwaway/pair-1.ml_dsa_87.key")
  DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_1=$(cat "$tmp/throwaway/pair-1.ecdsa_p384.key")
  export DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_1 DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_1
fi
bash "$scripts/verify-release-checksums.sh" "desktop/v$version" "$(dirname "$manifest")" "$(basename "$manifest")" >/dev/null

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
  ml=DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_$slot ec=DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_$slot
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
  echo "no signing pair is in $keys, so apps built from it would take no later update" >&2
  exit 1
fi

payload="$tmp/payload"
jq -cj '. + {channel: "stable"}' "$manifest" >"$payload"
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

mkdir -p "$out"
cp "$tmp/latest.json" "$out/"
