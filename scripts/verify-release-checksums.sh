#!/usr/bin/env bash
# Checks a release file against its release: SHA512SUMS.sig and
# SHA512SUMS.p384.sig must both verify over the statement for <tag>, with the
# ML-DSA-87 and ECDSA P-384 keys of one slot, `current` or `previous`, of
# KUBETAIL_RELEASE_KEYS (by default the committed release-keys.json), and the
# file's SHA-512 must be its line's in SHA512SUMS. The line is matched by the
# file's whole name, literally, and exactly one must match.
#
#   bash scripts/verify-release-checksums.sh <tag> <dir> <file>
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

if [ $# -ne 3 ]; then
  echo "usage: verify-release-checksums.sh <tag> <dir> <file>" >&2
  exit 2
fi
tag=$1 dir=$2 file=$3
keys=${KUBETAIL_RELEASE_KEYS:-$scripts/../release-keys.json}
release_checksums_require_tag "$tag"
ml_dsa_require_openssl

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# The digest is read from the copy whose signatures verified.
release_checksums_verify "$keys" "$tag" "$dir" "$tmp"

want=$(f=$file awk '
  substr($0, 1, 128) !~ /[^0-9a-f]/ && substr($0, 129, 2) == "  " &&
  substr($0, 131) == ENVIRON["f"] { n++; h = substr($0, 1, 128) }
  END { if (n == 1) print h }' "$tmp/SHA512SUMS")
if [ -z "$want" ]; then
  echo "SHA512SUMS does not list $file exactly once" >&2
  exit 1
fi
got=$(openssl dgst -sha512 -r <"$dir/$file" | cut -d' ' -f1)
if [ "$got" != "$want" ]; then
  echo "$file does not match its line in SHA512SUMS" >&2
  exit 1
fi
echo "$file: OK"
