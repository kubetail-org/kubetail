#!/usr/bin/env bash
# Fails unless <product>/v<version> is a published final: not a draft, not
# a pre-release. publish-desktop-updates.yml and publish-cli-updates.yml run
# it before they plan, sign and write, since a release can be changed while a
# job waits for approval. Needs GH_TOKEN and GH_REPO.
#
#   bash scripts/check-release-published.sh <cli|desktop> <version>
set -euo pipefail

if [ $# -ne 2 ]; then
  echo "usage: check-release-published.sh <cli|desktop> <version>" >&2
  exit 2
fi
case "$1" in cli | desktop) ;; *)
  echo "not a product with update manifests: $1" >&2
  exit 2
  ;;
esac
tag=$1/v$2

state=$(gh release view "$tag" --json isDraft,isPrerelease --jq '"\(.isDraft) \(.isPrerelease)"')
if [ "$state" != "false false" ]; then
  echo "$tag is a draft or a pre-release" >&2
  exit 1
fi
