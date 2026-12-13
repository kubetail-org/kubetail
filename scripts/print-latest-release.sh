#!/usr/bin/env bash
# Prints a component's latest release: the highest stable version among the
# tags on stdin, one per line, without its `<component>/v` prefix. Prints
# nothing when the component has no stable release. A prerelease is never the
# latest.
#
#   gh api --paginate repos/<owner>/<repo>/tags --jq '.[].name' |
#     bash scripts/print-latest-release.sh <component>
set -euo pipefail

if [ $# -ne 1 ]; then
  echo "usage: print-latest-release.sh <component>" >&2
  exit 2
fi
component=$1

# sed -n prints only the stable tags and, unlike grep, succeeds on none, so
# pipefail reports a real failure rather than an empty answer.
sed -nE "s|^${component}/v([0-9]+\.[0-9]+\.[0-9]+)$|\1|p" |
  sort -t. -k1,1n -k2,2n -k3,3n |
  tail -n 1
