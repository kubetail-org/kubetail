#!/usr/bin/env bash
# Builds Kubetail Desktop's .deb and .rpm for this machine's architecture into
# <out dir>, named kubetail-desktop-<version>-linux-<arch>.<ext>.
# release-desktop.yml and check-builds-desktop.yml run it through
# `make build-desktop-linux-packages`.
#
# It bundles what is already built: the Local Server in src-tauri/binaries/ and
# bwrap and pasta in src-tauri/linux/. VERSION is the app's SemVer version;
# RPM_VERSION and RPM_RELEASE are the rpm's, since an RPM version cannot hold
# a prerelease's `-` (check-release-version.sh prints a release's).
#
# Usage: VERSION=… RPM_VERSION=… RPM_RELEASE=… scripts/build-linux-packages.sh <out dir>
set -euo pipefail

out_dir="${1:?usage: build-linux-packages.sh <out dir>}"
: "${VERSION:?VERSION is required}"
: "${RPM_VERSION:?RPM_VERSION is required}"
: "${RPM_RELEASE:?RPM_RELEASE is required}"

case "$(uname -m)" in
  x86_64) arch=amd64 ;;
  aarch64) arch=arm64 ;;
  *)
    echo "no Linux package for $(uname -m)" >&2
    exit 1
    ;;
esac

cd "$(dirname "$0")/.."
bundle_dir="${CARGO_TARGET_DIR:-src-tauri/target}/release/bundle"

# The Local Server is prebuilt, so beforeBuildCommand builds the webview alone.
pnpm tauri build --bundles deb \
  -c "{\"version\":\"$VERSION\",\"build\":{\"beforeBuildCommand\":\"pnpm build\"}}"

# Tauri takes only a SemVer version, so the rpm bundles the binary built above
# under the RPM version and release.
pnpm tauri bundle --bundles rpm \
  -c "{\"version\":\"$RPM_VERSION\",\"bundle\":{\"linux\":{\"rpm\":{\"release\":\"$RPM_RELEASE\"}}}}"

# Tauri names the files after productName. A target that is not a directory
# makes cp fail unless the glob matches exactly one file.
mkdir -p "$out_dir"
cp "$bundle_dir"/deb/*.deb "$out_dir/kubetail-desktop-$VERSION-linux-$arch.deb"
cp "$bundle_dir"/rpm/*.rpm "$out_dir/kubetail-desktop-$VERSION-linux-$arch.rpm"
