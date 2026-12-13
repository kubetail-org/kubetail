#!/usr/bin/env bash
# Downloads the live updater envelope, s3://<bucket>/<prefix>/latest.json, into
# <dir>, which it creates. check-update-upload.sh checks against what it
# leaves, so a listing or a download that fails fails the script: an empty
# <dir> means no envelope, never a read that failed. Listing, unlike a read,
# tells a missing envelope from a refused one, which S3 answers alike without
# s3:ListBucket.
#
#   bash scripts/download-live-update-envelope.sh <bucket> <prefix> <dir>
set -euo pipefail

if [ $# -ne 3 ]; then
  echo "usage: download-live-update-envelope.sh <bucket> <prefix> <dir>" >&2
  exit 2
fi
bucket=$1 prefix=$2 dir=$3

mkdir "$dir"
# Text output separates keys by tabs, and pages by newlines; an empty page is
# None. The prefix also lists longer keys, such as latest.json.bak.
keys=$(aws s3api list-objects-v2 --bucket "$bucket" --prefix "$prefix/latest.json" \
  --query 'Contents[].Key' --output text)
# Not grep -q: it would stop reading at the match, and tr's SIGPIPE would then
# fail the pipeline and pass a live envelope off as none.
if tr '\t' '\n' <<<"$keys" | grep -xF "$prefix/latest.json" >/dev/null; then
  aws s3 cp "s3://$bucket/$prefix/latest.json" "$dir/latest.json" --only-show-errors
fi
