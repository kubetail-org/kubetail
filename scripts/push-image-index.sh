#!/usr/bin/env bash
# Pushes an image index's bytes as <repository>:<tag> with oras and prints
# their digest, the SHA-256 of the file. The digest oras reports is computed
# from the same bytes, which says nothing of what the registry stored, so the
# script fetches <repository>@<digest> back and fails unless the registry
# serves the file's bytes.
#
#   bash scripts/push-image-index.sh <repository>:<tag> <index file>
set -euo pipefail

if [ $# -ne 2 ]; then
  echo "usage: push-image-index.sh <repository>:<tag> <index file>" >&2
  exit 2
fi
ref=$1 file=$2
repository=${ref%:*} tag=${ref##*:}
if [ "$repository" = "$ref" ] || [ -z "$repository" ] || [ -z "$tag" ] || [[ "$tag" == */* ]]; then
  echo "not a <repository>:<tag>: $ref" >&2
  exit 2
fi
# oras takes the first part of a name as the registry: given kubetail/x it
# would dial a host named kubetail.
if [[ "${repository%%/*}" != *.* ]]; then
  echo "not a repository with its registry first: $repository" >&2
  exit 2
fi

digest=sha256:$(openssl dgst -sha256 -r <"$file" | cut -d' ' -f1)
oras manifest push "$ref" "$file" >&2

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
oras manifest fetch "$repository@$digest" >"$tmp/fetched"
if ! cmp -s "$file" "$tmp/fetched"; then
  echo "$repository@$digest does not serve the bytes of $file" >&2
  exit 1
fi
echo "$digest"
