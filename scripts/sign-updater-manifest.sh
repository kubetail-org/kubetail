#!/usr/bin/env bash
# Signs a desktop final's unsigned updater manifest for the stable channel, once
# per updater pair, and writes each pair's envelope, latest-<pair id>.json, to
# <out dir>. Prints each envelope's name.
#
# Before it reads a key, it requires:
#   - <version> a final, the manifest's version, and the manifest exactly the
#     shape write-updater-manifest.sh writes;
#   - the manifest vouched for by the release key pair: SHA512SUMS, .sig and
#     .p384.sig beside it verify for desktop/v<version>
#     (verify-release-checksums.sh, against KUBETAIL_RELEASE_KEYS).
#
# It signs with DESKTOP_UPDATE_MLDSA87_SIGNING_KEY and
# DESKTOP_UPDATE_ECDSAP384_SIGNING_KEY, which must be the `current` pair of
# KUBETAIL_UPDATE_KEYS (by default the committed update-keys.json), and, when
# both are set, the _PREVIOUS pair: a retired pair, for apps two rotations
# behind. No pair it signs with shares a key with the standby or another, and
# every check passes before any envelope is written.
#
# --throwaway-keys <dir>, for a dry run, reads no production key: it signs
# SHA512SUMS beside the manifest again with a throwaway release key pair, and
# the manifest with a throwaway current pair, and writes the throwaway
# update-keys.json, with a standby, to <dir>.
#
#   bash scripts/sign-updater-manifest.sh [--throwaway-keys <dir>] <manifest> <version> <out dir>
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

throwaway=''
if [ "${1:-}" = --throwaway-keys ]; then
  throwaway=${2:?usage: --throwaway-keys <dir>}
  shift 2
fi
if [ $# -ne 3 ]; then
  echo "usage: sign-updater-manifest.sh [--throwaway-keys <dir>] <manifest> <version> <out dir>" >&2
  exit 2
fi
manifest=$1 version=$2 out=$3
keys=${KUBETAIL_UPDATE_KEYS:-$scripts/../apps/desktop/src-tauri/update-keys.json}
if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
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
    and (.size | type == "number" and . > 0 and . == floor)
    and (.sha512 | type == "string" and test("^[0-9a-f]{128}$"))
    and (.minisign_signature | type == "string" and length > 0);
  type == "object"
  and keys == ["minisign_pubkey", "platforms", "version"]
  and (.version | type == "string")
  and (.minisign_pubkey | type == "string" and length > 0)
  and (.platforms | type == "object"
    and keys == ["darwin-aarch64", "darwin-x86_64", "windows-aarch64", "windows-x86_64"]
    and all(.[]; entry))' "$manifest" >/dev/null 2>&1; then
  echo "$manifest is not an unsigned updater manifest" >&2
  exit 1
fi
got=$(jq -r .version "$manifest")
if [ "$got" != "$version" ]; then
  echo "$manifest is version $got, not $version" >&2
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
  RELEASE_ECDSA_P384_SIGNING_KEY=$(cat "$tmp/throwaway/release.ecdsa_p384.key")
  export RELEASE_MLDSA87_SIGNING_KEY RELEASE_ECDSA_P384_SIGNING_KEY
  sums="$(dirname "$manifest")/SHA512SUMS"
  release_checksums_statement "desktop/v$version" SHA512SUMS "$sums" >"$tmp/throwaway/statement"
  bash "$scripts/sign-release.sh" "$tmp/throwaway/statement"
  cp "$tmp/throwaway/statement.sig" "$sums.sig"
  cp "$tmp/throwaway/statement.p384.sig" "$sums.p384.sig"

  update_keys='{}'
  for slot in current standby; do
    pair=$(update_keys_throwaway_pair "$tmp/throwaway" "$slot")
    openssl pkey -in "$tmp/throwaway/$slot.ml_dsa_87.key" -pubout -out "$tmp/throwaway/$slot.pem"
    endpoint="${UPDATE_ENDPOINT_PREFIX}latest-$(ml_dsa_key_id "$tmp/throwaway/$slot.pem").json"
    update_keys=$(jq --arg slot "$slot" --argjson pair "$pair" --arg endpoint "$endpoint" \
      '.[$slot] = $pair + {$endpoint}' <<<"$update_keys")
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
  update_keys_pair "$keys" "$slot" "$tmp/pinned" >/dev/null
done

# Each pair's id sits beside its keys, in $tmp/<pair>.id.
update_keys_private_pair "$tmp/current.ml_dsa_87.key" "$tmp/current.ecdsa_p384.key" "$tmp" current >"$tmp/current.id"
for alg in ml_dsa_87 ecdsa_p384; do
  if ! cmp -s "$tmp/current.$alg.pem" "$tmp/pinned/current.$alg.pem"; then
    echo "the current pair's $alg secret is not the key $keys pins as current" >&2
    exit 1
  fi
done
pairs=(current)
if [ "$previous" = true ]; then
  update_keys_private_pair "$tmp/previous.ml_dsa_87.key" "$tmp/previous.ecdsa_p384.key" "$tmp" previous >"$tmp/previous.id"
  if update_keys_share "$tmp/previous" "$tmp/current" || cmp -s "$tmp/previous.id" "$tmp/current.id"; then
    echo "the previous pair shares a key or an envelope with the current pair" >&2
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

mkdir "$tmp/out"
for pair in "${pairs[@]}"; do
  id=$(cat "$tmp/$pair.id")
  signed="$tmp/$pair.manifest"
  jq -cj --arg id "$id" '. + {format: "kubetail-desktop-update/1", channel: "stable", key_id: $id}' \
    "$manifest" >"$signed"
  ml_dsa_sign "$tmp/$pair.ml_dsa_87.key" "$signed" "$tmp/$pair.ml_dsa_87.pem"
  ecdsa_sign "$tmp/$pair.ecdsa_p384.key" "$signed" "$tmp/$pair.ecdsa_p384.pem"
  jq -n --arg m "$(openssl base64 -A <"$signed")" \
    --arg ml "$(openssl base64 -A <"$signed.sig")" \
    --arg ec "$(openssl base64 -A <"$signed.p384.sig")" \
    '{manifest: $m, ml_dsa_87_signature: $ml, ecdsa_p384_signature: $ec}' >"$tmp/out/latest-$id.json"
done

mkdir -p "$out"
for pair in "${pairs[@]}"; do
  id=$(cat "$tmp/$pair.id")
  cp "$tmp/out/latest-$id.json" "$out/"
  echo "latest-$id.json"
done
