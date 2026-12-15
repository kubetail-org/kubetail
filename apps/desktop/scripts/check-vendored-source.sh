#!/usr/bin/env bash
# Builds Kubetail Desktop from its vendored source with no network, as a build
# farm does: in an Ubuntu 22.04 container started with --network none, it
# unpacks the archive and builds the Local Server, bwrap, pasta and the host as
# VENDORED.md says. A dependency the archive lacks fails the build, and so does
# a Local Server or host that does not report the version the archive is named for.
# check-builds-desktop.yml runs it daily on main.
#
# The container takes the system libraries from apt, before its network goes,
# and Go and Rust from this machine: the toolchains this repo pins, mounted
# read-only. Rust runs without rustup, as a distro's does, so
# rust-toolchain.toml is not read.
#
# Usage: scripts/check-vendored-source.sh <archive>   (needs docker, and Go and
#   Rust installed as the repo pins them)
set -euo pipefail

archive="$(realpath "${1:?usage: check-vendored-source.sh <archive>}")"
version="$(basename "$archive" -vendored.tar.gz)"
version="${version#kubetail-desktop-}"
cd "$(dirname "$0")/.."
goroot="$(go env GOROOT)"
rust_sysroot="$(cd src-tauri && rustc --print sysroot)"
image="kubetail-desktop-vendored-check"
# The build runs in a directory of this machine, as this user, rather than in
# the container's own layer, which a Docker VM may keep small.
work="$(mktemp -d)"

container="$(docker create ubuntu:22.04 bash -c '
  apt-get update &&
  DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
    libwebkit2gtk-4.1-dev libgtk-3-dev libayatana-appindicator3-dev librsvg2-dev \
    build-essential pkg-config meson ninja-build libcap-dev xz-utils')"
trap 'docker rm -f "$container" >/dev/null; docker rmi -f "$image" >/dev/null 2>&1; rm -rf "$work"' EXIT
docker start -a "$container"
docker commit "$container" "$image" >/dev/null

docker run --rm --network none --user "$(id -u):$(id -g)" \
  -v "$archive:/vendored.tar.gz:ro" \
  -v "$work:/build" \
  -v "$goroot:/opt/go:ro" \
  -v "$rust_sysroot:/opt/rust:ro" \
  -e PATH=/opt/go/bin:/opt/rust/bin:/usr/sbin:/usr/bin:/sbin:/bin \
  -e HOME=/build/home -e TMPDIR=/build/tmp -e GOTOOLCHAIN=local -e GOPROXY=off \
  "$image" bash -euo pipefail -c '
    mkdir "$TMPDIR"
    tar -xzf /vendored.tar.gz -C /build
    cd /build/kubetail-desktop-*/apps/desktop
    go run scripts/build-server.go
    bash scripts/build-bwrap.sh
    bash scripts/build-pasta.sh
    cd src-tauri
    cargo build --release --frozen --features tauri/custom-protocol
    # The expected version is an argument, not a variable of the environment
    # the builds ran in, so they can have read it from the archive alone.
    for bin in binaries/kubetail-local-server-* target/release/kubetail-desktop; do
      reported="$("$bin" --version)"
      [ "$reported" = "$1" ] ||
        { echo "$bin reports version $reported, not $1" >&2; exit 1; }
    done
    echo "✓ built kubetail-desktop $1 with no network"
  ' check-vendored-source "$version"
