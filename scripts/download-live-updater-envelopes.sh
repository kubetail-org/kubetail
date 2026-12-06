#!/usr/bin/env bash
# Downloads every live updater envelope, s3://<bucket>/<prefix>/latest-<id>.json,
# into <dir>, which it creates. plan-updater-upload.sh plans against what it
# leaves, so a listing or a download that fails fails the script: an empty
# <dir> means an empty prefix, never a read that failed. Listing, unlike a
# read, tells a missing envelope from a refused one, which S3 answers alike
# without s3:ListBucket. Any other key under the prefix, nested deeper or
# otherwise named, is skipped: no app reads it, and saved by its basename it
# could stand in for a live envelope.
#
#   bash scripts/download-live-updater-envelopes.sh <bucket> <prefix> <dir>
set -euo pipefail

if [ $# -ne 3 ]; then
  echo "usage: download-live-updater-envelopes.sh <bucket> <prefix> <dir>" >&2
  exit 2
fi
bucket=$1 prefix=$2 dir=$3

mkdir "$dir"
# Captured before the loop, so a failed listing ends the script.
keys=$(aws s3api list-objects-v2 --bucket "$bucket" --prefix "$prefix/latest-" \
  --query 'Contents[].Key' --output text)
# Text output separates keys by tabs, and pages by newlines; an empty page is
# None.
tr '\t' '\n' <<<"$keys" | while read -r key; do
  case "$key" in "" | None) continue ;; esac
  if [[ ! "$key" =~ ^"$prefix"/latest-[0-9A-F]{16}\.json$ ]]; then
    echo "skipping $key: not an envelope" >&2
    continue
  fi
  aws s3 cp "s3://$bucket/$key" "$dir/$(basename "$key")" --only-show-errors
done
