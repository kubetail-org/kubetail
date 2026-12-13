#!/usr/bin/env bash
# Checks a release's SHA512SUMS without a file: SHA512SUMS.sig and
# SHA512SUMS.p384.sig in <dir> must both verify over the statement for <tag>,
# with the ML-DSA-87 and ECDSA P-384 keys of one slot, `current` or
# `previous`, of KUBETAIL_RELEASE_KEYS (by default the committed
# release-keys.json). The CLI's update manifest names no release file, so its
# publication and its daily check need the release key pair to vouch for the
# tag alone.
#
#   bash scripts/verify-release-statement.sh <tag> <dir>
set -euo pipefail

scripts=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=scripts/lib/ml-dsa.sh
. "$scripts/lib/ml-dsa.sh"
# shellcheck source=scripts/lib/ecdsa.sh
. "$scripts/lib/ecdsa.sh"
# shellcheck source=scripts/lib/release-keys.sh
. "$scripts/lib/release-keys.sh"
# shellcheck source=scripts/lib/release-checksums.sh
. "$scripts/lib/release-checksums.sh"

if [ $# -ne 2 ]; then
  echo "usage: verify-release-statement.sh <tag> <dir>" >&2
  exit 2
fi
tag=$1 dir=$2
keys=${KUBETAIL_RELEASE_KEYS:-$scripts/../release-keys.json}
release_checksums_require_tag "$tag"
ml_dsa_require_openssl

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

release_checksums_verify "$keys" "$tag" "$dir" "$tmp"
echo "SHA512SUMS: OK"
