#!/usr/bin/env bash
# Builds kubetail-<version>-vendored.tar.gz into <out dir>: the source every
# CLI channel that builds from source (Launchpad, COPR, OBS, the AUR, Alpine,
# GURU, MacPorts) downloads from the release, and that release-cli.yml builds
# the binaries from. Its name and layout are their contract.
# It holds, under kubetail-<version>/ and at their paths in the repo:
#
# - every file git tracks;
# - the prebuilt UI, apps/web/dist, in dashboard/website/, which the binary
#   embeds, so a farm needs no Node or pnpm;
# - the CLI's Go modules, from `go mod vendor`, in cli/vendor/, so
#   `go build -mod=vendor` in cli/ needs no network.
#
# It reads the UI already built, so make build-web runs first. The archive is
# reproducible: the same commit and UI give the same bytes on any runner.
#
# Usage: VERSION=… cli/scripts/build-vendored-source.sh <out dir>
#   VERSION is SemVer, as the cli/v<semver> tag names it.
#   (needs git, Go, GNU tar and gzip)
set -euo pipefail

out_dir="${1:?usage: build-vendored-source.sh <out dir>}"
: "${VERSION:?VERSION is required}"
number='(0|[1-9][0-9]*)'
# A prerelease identifier: a number, or letters, digits and hyphens with at
# least one that is no digit.
identifier="($number|[0-9]*[A-Za-z-][0-9A-Za-z-]*)"
metadata='[0-9A-Za-z-]+'
if [[ ! "$VERSION" =~ ^$number\.$number\.$number(-$identifier(\.$identifier)*)?(\+$metadata(\.$metadata)*)?$ ]]; then
  echo "VERSION \"$VERSION\" is not SemVer: want <x>.<y>.<z>[-<prerelease>][+<build>]" >&2
  exit 1
fi

REPO="$(git -C "$(dirname "$0")" rev-parse --show-toplevel)"
NAME="kubetail-$VERSION"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
TREE="$WORK/$NAME"

if [ ! -f "$REPO/apps/web/dist/index.html" ]; then
  echo "no UI in $REPO/apps/web/dist: run make build-web" >&2
  exit 1
fi

mkdir -p "$TREE"
git -C "$REPO" ls-files -z | tar -C "$REPO" --null -T - -cf - | tar -C "$TREE" -xf -
rm -rf "$TREE/dashboard/website"
cp -R "$REPO/apps/web/dist" "$TREE/dashboard/website"

# In the copy, so its replace directives resolve to the copy's siblings.
(cd "$TREE/cli" && GOWORK=off go mod vendor)

# Fixed order, owners, modes and times, and no gzip timestamp, so the bytes
# depend on the commit, the UI and the CLI's dependencies alone.
mkdir -p "$out_dir"
archive="$out_dir/$NAME-vendored.tar.gz"
tar -C "$WORK" --format=gnu --sort=name --mtime=@0 \
  --owner=0 --group=0 --numeric-owner --mode=u+rwX,go+rX,go-w \
  -cf - "$NAME" | gzip -9n > "$archive"
echo "✓ $archive ($(du -h "$archive" | cut -f1))"
