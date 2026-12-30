#!/usr/bin/env bash
# Checks that every image a Dockerfile pulls has a build for each platform given.
# A tag's index gains its platforms one at a time after a release, riscv64 among
# the last, so a digest pinned early can lack one that the tag has now.
#
#   bash scripts/check-base-image-platforms.sh <Dockerfile> <os/arch>...
#
# Reads the images' registries through docker buildx.
set -euo pipefail

if [ $# -lt 2 ]; then
  echo "usage: $0 <Dockerfile> <os/arch>..." >&2
  exit 2
fi
dockerfile="$1"
shift

# Every pulled image is pinned by digest (scripts/check-image-digests.sh), and no
# stage is, so the digest tells the two apart.
images="$(awk '
  toupper($1) == "FROM" || toupper($1) == "COPY" {
    for (i = 2; i <= NF; i++) {
      sub(/^--from=/, "", $i)
      if ($i ~ /@sha256:[0-9a-f]+$/) print $i
    }
  }
' "$dockerfile" | sort -u)"
if [ -z "$images" ]; then
  echo "$dockerfile pulls no image pinned by digest" >&2
  exit 1
fi

status=0
for image in $images; do
  platforms="$(docker buildx imagetools inspect --raw "$image" |
    jq -r '.manifests[]?.platform | "\(.os)/\(.architecture)"')"
  for want in "$@"; do
    if ! grep -qxF "$want" <<<"$platforms"; then
      echo "$dockerfile: $image has no $want" >&2
      status=1
    fi
  done
done

if [ "$status" -ne 0 ]; then
  echo "pin the tag's current digest, once docker buildx imagetools inspect <image>:<tag> lists the platform" >&2
fi
exit "$status"
