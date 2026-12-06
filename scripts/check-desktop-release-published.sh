#!/usr/bin/env bash
# Fails unless desktop/v<version> is a published final: not a draft, not a
# pre-release. publish-desktop-updates.yml runs it before it plans, signs and
# writes, since a release can be changed while a job waits for approval.
# Needs GH_TOKEN and GH_REPO.
#
#   bash scripts/check-desktop-release-published.sh <version>
set -euo pipefail

if [ $# -ne 1 ]; then
  echo "usage: check-desktop-release-published.sh <version>" >&2
  exit 2
fi
tag=desktop/v$1

state=$(gh release view "$tag" --json isDraft,isPrerelease --jq '"\(.isDraft) \(.isPrerelease)"')
if [ "$state" != "false false" ]; then
  echo "$tag is a draft or a pre-release" >&2
  exit 1
fi
