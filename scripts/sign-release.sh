#!/usr/bin/env bash
# Signs each file with the release key's pair: to <file>.sig with
# RELEASE_MLDSA87_SIGNING_KEY and to <file>.p384.sig with
# RELEASE_ECDSA_P384_SIGNING_KEY, each an unencrypted PKCS#8 PEM. Each must be
# its algorithm's `current` key in KUBETAIL_RELEASE_KEYS, by default the
# committed release-keys.json, so a release cut while a secret and the commit
# disagree ships nothing, and a previous key never signs.
#
#   bash scripts/sign-release.sh <file>...
set -euo pipefail

dir=$(dirname "$0")
# shellcheck source=scripts/lib/ml-dsa.sh
. "$dir/lib/ml-dsa.sh"
# shellcheck source=scripts/lib/ecdsa.sh
. "$dir/lib/ecdsa.sh"
# shellcheck source=scripts/lib/release-keys.sh
. "$dir/lib/release-keys.sh"

if [ $# -eq 0 ]; then
  echo "usage: sign-release.sh <file>..." >&2
  exit 2
fi
keys=${KUBETAIL_RELEASE_KEYS:-$dir/../release-keys.json}
for var in RELEASE_MLDSA87_SIGNING_KEY RELEASE_ECDSA_P384_SIGNING_KEY; do
  if [ -z "${!var:-}" ]; then
    echo "$var is not set" >&2
    exit 1
  fi
done
bash "$dir/check-release-keys.sh" "$keys"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
(
  umask 077
  printf '%s\n' "$RELEASE_MLDSA87_SIGNING_KEY" >"$tmp/ml_dsa_87.pem"
  printf '%s\n' "$RELEASE_ECDSA_P384_SIGNING_KEY" >"$tmp/ecdsa_p384.pem"
)
for alg in $RELEASE_KEY_ALGORITHMS; do
  release_key "$keys" current "$alg" "$tmp/current.$alg.pem"
done

for file in "$@"; do
  ml_dsa_sign "$tmp/ml_dsa_87.pem" "$file" "$tmp/current.ml_dsa_87.pem"
  ecdsa_sign "$tmp/ecdsa_p384.pem" "$file" "$tmp/current.ecdsa_p384.pem"
done
