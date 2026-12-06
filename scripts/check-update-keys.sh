#!/usr/bin/env bash
# Checks the desktop updater's update-keys.json, the public halves of the
# pairs every installed app trusts, with no private key. `current` and
# `standby` are both set; each holds an ML-DSA-87 key as `ml_dsa_87`, an ECDSA
# P-384 key as `ecdsa_p384`, and the endpoint named for its id; no key is in
# two places. An empty key is a placeholder, refused.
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
if extra=$(jq -er 'keys - ["current", "standby"] | select(length > 0) | join(", ")' "$keys"); then
  echo "$keys has unknown fields: $extra" >&2
  exit 1
fi
if extra=$(jq -er '[.[] | objects | keys[]] - ["ml_dsa_87", "ecdsa_p384", "endpoint"] | unique | select(length > 0) | join(", ")' "$keys"); then
  echo "$keys has unknown pair fields: $extra" >&2
  exit 1
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

for slot in current standby; do
  id=$(update_keys_pair "$keys" "$slot" "$tmp")
  endpoint=$(jq -r --arg slot "$slot" '.[$slot].endpoint // "" | strings' "$keys")
  if [ "$endpoint" != "${UPDATE_ENDPOINT_PREFIX}latest-$id.json" ]; then
    echo "$keys's $slot endpoint is not ${UPDATE_ENDPOINT_PREFIX}latest-$id.json, named for its pair" >&2
    exit 1
  fi
done
if update_keys_share "$tmp/current" "$tmp/standby"; then
  echo "$keys holds one key in both pairs" >&2
  exit 1
fi
