#!/usr/bin/env bash
# Checks the desktop updater's update-keys.json, the public halves of the
# pairs an app built from it trusts, with no private key: `pairs` lists at
# least two; each holds an ML-DSA-87 key as `ml_dsa_87` and an ECDSA P-384 key
# as `ecdsa_p384`; no key is in two pairs. An empty key is a placeholder,
# refused.
#
#   bash scripts/check-update-keys.sh <update-keys.json>
set -euo pipefail

lib="$(dirname "$0")/lib"
# shellcheck source=scripts/lib/ml-dsa.sh
. "$lib/ml-dsa.sh"
# shellcheck source=scripts/lib/ecdsa.sh
. "$lib/ecdsa.sh"
# shellcheck source=scripts/lib/release-keys.sh
. "$lib/release-keys.sh"
# shellcheck source=scripts/lib/update-keys.sh
. "$lib/update-keys.sh"

keys=${1:?usage: check-update-keys.sh <update-keys.json>}
ml_dsa_require_openssl

if ! jq -e 'type == "object"' "$keys" >/dev/null 2>&1; then
  echo "$keys is not a JSON object" >&2
  exit 1
fi
if extra=$(jq -er 'keys - ["pairs"] | select(length > 0) | join(", ")' "$keys"); then
  echo "$keys has unknown fields: $extra" >&2
  exit 1
fi
count=$(update_keys_count "$keys")
if extra=$(jq -er '[.pairs[] | objects | keys[]] - ["ml_dsa_87", "ecdsa_p384"] | unique | select(length > 0) | join(", ")' "$keys"); then
  echo "$keys has unknown pair fields: $extra" >&2
  exit 1
fi
# One pair lost would strand every app built from the file.
if [ "$count" -lt 2 ]; then
  echo "$keys lists $count pairs, not at least two" >&2
  exit 1
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

for ((n = 1; n <= count; n++)); do
  update_keys_pair "$keys" "$n" "$tmp"
done
for ((a = 1; a <= count; a++)); do
  for ((b = a + 1; b <= count; b++)); do
    if update_keys_share "$tmp/pair-$a" "$tmp/pair-$b"; then
      echo "$keys holds one key in pairs $a and $b" >&2
      exit 1
    fi
  done
done
