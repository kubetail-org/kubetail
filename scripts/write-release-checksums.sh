#!/usr/bin/env bash
# Writes SHA256SUMS and SHA512SUMS over a release's files, in the format
# sha256sum and sha512sum print, then signs each list's statement with the
# release key's pair (sign-release.sh): to <list>.sig with ML-DSA-87 and
# <list>.p384.sig with ECDSA P-384. Neither list names the other or a
# signature.
#
# --throwaway-keys, for a dry run, signs with keys it makes, against a
# release-keys.json it makes with no gpg, so no release key is read.
#
#   bash scripts/write-release-checksums.sh [--throwaway-keys] <tag> <dir>
set -euo pipefail

scripts=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=scripts/lib/ml-dsa.sh
. "$scripts/lib/ml-dsa.sh"
# shellcheck source=scripts/lib/release-checksums.sh
. "$scripts/lib/release-checksums.sh"

throwaway=false
if [ "${1:-}" = --throwaway-keys ]; then
  throwaway=true
  shift
fi
if [ $# -ne 2 ]; then
  echo "usage: write-release-checksums.sh [--throwaway-keys] <tag> <dir>" >&2
  exit 2
fi
tag=$1 dir=$2
release_checksums_require_tag "$tag"
ml_dsa_require_openssl

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

if [ "$throwaway" = true ]; then
  openssl genpkey -algorithm ML-DSA-87 -out "$tmp/ml_dsa_87.pem"
  openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-384 -pkeyopt ec_param_enc:named_curve \
    -out "$tmp/ecdsa_p384.pem"
  for alg in ml_dsa_87 ecdsa_p384; do
    openssl pkey -in "$tmp/$alg.pem" -pubout -outform DER | openssl base64 -A >"$tmp/$alg.der64"
  done
  jq -n --rawfile ml_dsa_87 "$tmp/ml_dsa_87.der64" --rawfile ecdsa_p384 "$tmp/ecdsa_p384.der64" \
    '{current: {$ml_dsa_87, $ecdsa_p384}}' >"$tmp/release-keys.json"
  export KUBETAIL_RELEASE_KEYS="$tmp/release-keys.json"
  RELEASE_MLDSA87_SIGNING_KEY=$(cat "$tmp/ml_dsa_87.pem")
  RELEASE_ECDSA_P384_SIGNING_KEY=$(cat "$tmp/ecdsa_p384.pem")
  export RELEASE_MLDSA87_SIGNING_KEY RELEASE_ECDSA_P384_SIGNING_KEY
fi

cd "$dir"
files=()
while IFS= read -r name; do
  case "$name" in
  SHA256SUMS* | SHA512SUMS*)
    echo "$dir already holds $name" >&2
    exit 1
    ;;
  *\\*)
    echo "a release file's name holds a backslash: $name" >&2
    exit 1
    ;;
  esac
  [ -f "$name" ] || {
    echo "$dir/$name is not a file" >&2
    exit 1
  }
  files+=("$name")
done < <(LC_ALL=C ls -A)
if [ ${#files[@]} -eq 0 ]; then
  echo "$dir holds no files" >&2
  exit 1
fi

for bits in 256 512; do
  list=SHA${bits}SUMS
  for name in "${files[@]}"; do
    # Hashed apart from printf, which would hide a failure.
    digest=$(openssl dgst -sha$bits -r <"$name" | cut -d' ' -f1)
    printf '%s  %s\n' "$digest" "$name"
  done >"$tmp/$list"
  release_checksums_statement "$tag" "$list" "$tmp/$list" >"$tmp/$list.statement"
  bash "$scripts/sign-release.sh" "$tmp/$list.statement"
  cp "$tmp/$list" "$list"
  cp "$tmp/$list.statement.sig" "$list.sig"
  cp "$tmp/$list.statement.p384.sig" "$list.p384.sig"
done
