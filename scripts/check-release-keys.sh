#!/usr/bin/env bash
# Checks release-keys.json, the release keys' public halves, with no private
# key. `current` is set and `previous` may be: each slot holds one key per
# algorithm, an ML-DSA-87 key as `ml_dsa_87` and an ECDSA P-384 key as
# `ecdsa_p384`, and no key is in two slots. `gpg` is the bot's GPG primary key
# fingerprint, which sign-release-gpg.sh requires; it has no slots, since an
# OpenPGP key rotates its signing subkeys under its primary. An empty value is
# a placeholder, refused.
#
#   bash scripts/check-release-keys.sh <release-keys.json>
set -euo pipefail

lib="$(dirname "$0")/lib"
# shellcheck source=scripts/lib/ml-dsa.sh
. "$lib/ml-dsa.sh"
# shellcheck source=scripts/lib/ecdsa.sh
. "$lib/ecdsa.sh"
# shellcheck source=scripts/lib/release-keys.sh
. "$lib/release-keys.sh"

keys=${1:?usage: check-release-keys.sh <release-keys.json>}
ml_dsa_require_openssl

if ! jq -e 'type == "object"' "$keys" >/dev/null 2>&1; then
  echo "$keys is not a JSON object" >&2
  exit 1
fi
if extra=$(jq -er 'keys - ["current", "previous", "gpg"] | select(length > 0) | join(", ")' "$keys"); then
  echo "$keys has unknown fields: $extra" >&2
  exit 1
fi
if extra=$(jq -er '[del(.gpg)[] | objects | keys[] | select(. != "ml_dsa_87" and . != "ecdsa_p384")] | unique | select(length > 0) | join(", ")' "$keys"); then
  echo "$keys has keys of unknown algorithms: $extra" >&2
  exit 1
fi
if jq -e 'has("gpg")' "$keys" >/dev/null &&
  ! jq -er '.gpg | strings | test("^([0-9A-F]{40}|[0-9A-F]{64})$")' "$keys" >/dev/null; then
  echo "$keys's gpg is not a fingerprint of 40 or 64 uppercase hex digits" >&2
  exit 1
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

slots=(current)
if jq -e 'has("previous")' "$keys" >/dev/null; then
  slots+=(previous)
fi
for slot in "${slots[@]}"; do
  for alg in $RELEASE_KEY_ALGORITHMS; do
    release_key "$keys" "$slot" "$alg" "$tmp/$slot.$alg.pem"
  done
done
if [ ${#slots[@]} -eq 2 ]; then
  for alg in $RELEASE_KEY_ALGORITHMS; do
    if cmp -s "$tmp/current.$alg.pem" "$tmp/previous.$alg.pem"; then
      echo "$keys holds one $alg key as both current and previous" >&2
      exit 1
    fi
  done
fi
