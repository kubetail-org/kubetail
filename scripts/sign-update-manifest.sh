#!/usr/bin/env bash
# Signs a desktop final's unsigned update manifest for the stable channel and
# writes its DSSE envelope, latest.json, to <out dir>. The payload is the
# manifest with `channel` added; each key of each pair in service signs it, and
# the envelope's keyid names each key by its id.
#
# Before it reads a key, it requires:
#   - <version> a final, the manifest's version, and the manifest exactly the
#     shape write-update-manifest.sh writes;
#   - the manifest vouched for by the release key pair: SHA512SUMS, .sig and
#     .p384.sig beside it verify for desktop/v<version>
#     (verify-release-checksums.sh, against KUBETAIL_RELEASE_KEYS).
#
# It signs with DESKTOP_UPDATE_MLDSA87_SIGNING_KEY and
# DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY, which must be the `current` pair of
# KUBETAIL_UPDATE_KEYS (by default the committed update-keys.json), and, when
# both are set, the _PREVIOUS pair: a retired pair, for apps two rotations
# behind. No pair it signs with shares a key with the standby or another, and
# every check passes before the envelope is written.
#
# --throwaway-keys <dir>, for a dry run, reads no production key: it signs
# SHA512SUMS beside the manifest again with a throwaway release key pair, and
# the manifest with a throwaway current pair, and writes the throwaway
# update-keys.json, with a standby, to <dir>.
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

  update_keys='{}'
  for slot in current standby; do
    pair=$(update_keys_throwaway_pair "$tmp/throwaway" "$slot")
    update_keys=$(jq --arg slot "$slot" --argjson pair "$pair" '.[$slot] = $pair' <<<"$update_keys")
  done
  mkdir -p "$throwaway"
  keys="$throwaway/update-keys.json"
  printf '%s\n' "$update_keys" >"$keys"
  DESKTOP_UPDATE_MLDSA87_SIGNING_KEY=$(cat "$tmp/throwaway/current.ml_dsa_87.key")
  DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY=$(cat "$tmp/throwaway/current.ecdsa_p384.key")
  unset DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_PREVIOUS DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_PREVIOUS
fi
bash "$scripts/verify-release-checksums.sh" "desktop/v$version" "$(dirname "$manifest")" "$(basename "$manifest")" >/dev/null

bash "$scripts/check-update-keys.sh" "$keys"
for var in DESKTOP_UPDATE_MLDSA87_SIGNING_KEY DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY; do
  if [ -z "${!var:-}" ]; then
    echo "$var is not set" >&2
    exit 1
  fi
done
previous=false
if [ -n "${DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_PREVIOUS:-}" ] ||
  [ -n "${DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_PREVIOUS:-}" ]; then
  if [ -z "${DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_PREVIOUS:-}" ] ||
    [ -z "${DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_PREVIOUS:-}" ]; then
    echo "one of the previous pair's secrets is set without the other" >&2
    exit 1
  fi
  previous=true
fi

(
  umask 077
  printf '%s\n' "$DESKTOP_UPDATE_MLDSA87_SIGNING_KEY" >"$tmp/current.ml_dsa_87.key"
  printf '%s\n' "$DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY" >"$tmp/current.ecdsa_p384.key"
  if [ "$previous" = true ]; then
    printf '%s\n' "$DESKTOP_UPDATE_MLDSA87_SIGNING_KEY_PREVIOUS" >"$tmp/previous.ml_dsa_87.key"
    printf '%s\n' "$DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY_PREVIOUS" >"$tmp/previous.ecdsa_p384.key"
  fi
)

mkdir "$tmp/pinned"
for slot in current standby; do
  update_keys_pair "$keys" "$slot" "$tmp/pinned"
done

update_keys_private_pair "$tmp/current.ml_dsa_87.key" "$tmp/current.ecdsa_p384.key" "$tmp" current
for alg in ml_dsa_87 ecdsa_p384; do
  if ! cmp -s "$tmp/current.$alg.pem" "$tmp/pinned/current.$alg.pem"; then
    echo "the current pair's $alg secret is not the key $keys pins as current" >&2
    exit 1
  fi
done
pairs=(current)
if [ "$previous" = true ]; then
  update_keys_private_pair "$tmp/previous.ml_dsa_87.key" "$tmp/previous.ecdsa_p384.key" "$tmp" previous
  if update_keys_share "$tmp/previous" "$tmp/current"; then
    echo "the previous pair shares a key with the current pair" >&2
    exit 1
  fi
  pairs+=(previous)
fi
for pair in "${pairs[@]}"; do
  if update_keys_share "$tmp/$pair" "$tmp/pinned/standby"; then
    echo "the $pair pair shares a key with the standby, which signs nothing" >&2
    exit 1
  fi
done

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
