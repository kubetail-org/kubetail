#!/usr/bin/env bash
# Checks the desktop updater's update-keys.json, the public halves of the
# pairs every installed app trusts, with no private key. `current` and
# `standby` are both set; each holds an ML-DSA-87 key as `ml_dsa_87` and an
# ECDSA P-384 key as `ecdsa_p384`; no key is in two places. An empty key is a
# placeholder, refused.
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
if extra=$(jq -er '[.[] | objects | keys[]] - ["ml_dsa_87", "ecdsa_p384"] | unique | select(length > 0) | join(", ")' "$keys"); then
  echo "$keys has unknown pair fields: $extra" >&2
  exit 1
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

for slot in current standby; do
  update_keys_pair "$keys" "$slot" "$tmp"
done
if update_keys_share "$tmp/current" "$tmp/standby"; then
  echo "$keys holds one key in both pairs" >&2
  exit 1
fi
