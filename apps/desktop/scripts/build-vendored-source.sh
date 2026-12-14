#!/usr/bin/env bash
# Builds kubetail-desktop-<version>-vendored.tar.gz into <out dir>: the source a
# build farm (Launchpad, COPR, OBS) builds the Linux app from with no network,
# and a macOS port system (MacPorts) can build the macOS app from.
# It holds, under kubetail-desktop-<version>/ and at their paths in the repo:
#
# - the repo's LICENSE and every file git tracks under apps/desktop/ and local-server/;
# - the prebuilt webview, apps/desktop/dist, so a farm needs no Node or pnpm;
# - the server's Go modules, from `go work vendor`, in local-server/vendor/;
# - the host's crates for Linux and macOS, from `cargo vendor-filterer`, in
#   src-tauri/vendor/, with a src-tauri/.cargo/config.toml that builds from
#   them. Every other platform's crate is an empty stub;
# - bwrap's and pasta's pinned upstream tarballs, in src-tauri/linux/, which
#   build-bwrap.sh and build-pasta.sh then build from without fetching;
# - $VERSION, in tauri.conf.json, Cargo.toml, Cargo.lock and a VERSION file
#   build-sidecar.go reads, so the farm's plain commands stamp the release's
#   version as `tauri build -c` and KUBETAIL_SIDECAR_VERSION do.
#
# It reads the webview and the tarballs already built, so build-desktop-webview
# (or build-desktop-linux-packages), build-desktop-bwrap and build-desktop-pasta
# run first. The archive is reproducible: the same commit gives the same bytes
# on any runner, which lets the release check that every architecture built
# from the same source. VENDORED.md in the archive says how to build it.
#
# Usage: VERSION=… scripts/build-vendored-source.sh <out dir>
#   VERSION is SemVer, since Cargo builds from no other.
#   (needs git, Go, cargo-vendor-filterer, GNU tar and gzip)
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

DESKTOP="$(cd "$(dirname "$0")/.." && pwd)"
REPO="$(git -C "$DESKTOP" rev-parse --show-toplevel)"
NAME="kubetail-desktop-$VERSION"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
TREE="$WORK/$NAME"
DEST="$TREE/apps/desktop"

if [ ! -f "$DESKTOP/dist/index.html" ]; then
  echo "no webview in $DESKTOP/dist: run make build-desktop-webview" >&2
  exit 1
fi
if ! cargo vendor-filterer --help >/dev/null 2>&1; then
  echo "cargo-vendor-filterer is not installed: cargo install cargo-vendor-filterer --locked" >&2
  exit 1
fi

# stamp <file> <anchor> <target> <line>: replaces the first line matching the
# awk regex <target>, at or after the first matching <anchor>, with <line>.
# Fails when none matches, so a moved version key fails the build.
stamp() {
  awk -v anchor="$2" -v target="$3" -v line="$4" '
    !done && $0 ~ anchor { armed = 1 }
    armed && !done && $0 ~ target { $0 = line; done = 1 }
    { print }
    END { exit !done }' "$1" > "$1.new" ||
    { echo "found no version to stamp in $1" >&2; exit 1; }
  mv "$1.new" "$1"
}

mkdir -p "$TREE"
git -C "$REPO" ls-files -z -- LICENSE apps/desktop local-server |
  tar -C "$REPO" --null -T - -cf - | tar -C "$TREE" -xf -
cp -R "$DESKTOP/dist" "$DEST/dist"

printf '%s\n' "$VERSION" > "$DEST/VERSION"
stamp "$DEST/src-tauri/tauri.conf.json" '^[{]$' '^  "version": ' "  \"version\": \"$VERSION\","
stamp "$DEST/src-tauri/Cargo.toml" '^[[]package[]]$' '^version = ' "version = \"$VERSION\""
stamp "$DEST/src-tauri/Cargo.lock" '^name = "kubetail-desktop"$' '^version = ' "version = \"$VERSION\""

for prefix in bubblewrap passt; do
  matches=("$DESKTOP/src-tauri/linux/$prefix"-*.tar.xz)
  if [ "${#matches[@]}" -ne 1 ] || [ ! -f "${matches[0]}" ]; then
    echo "want one $prefix-*.tar.xz in $DESKTOP/src-tauri/linux, found: ${matches[*]}" >&2
    echo "run make build-desktop-bwrap build-desktop-pasta" >&2
    exit 1
  fi
  cp "${matches[0]}" "$DEST/src-tauri/linux/"
done

# The server's go.work makes it a workspace, so its vendor/ is the
# workspace's, and `go build` there reads it without -mod=vendor.
(cd "$REPO/local-server" && go work vendor -o "$TREE/local-server/vendor")

# Linux's and macOS's architectures, and the feature that embeds the webview.
# A farm's offline `cargo build --frozen` resolves the whole Cargo.lock, so
# the filter leaves a stub for each crate it drops rather than removing it.
# protoc-bin-vendored depends on every platform's protoc whatever the target,
# and picks one when the build script runs, so the others lose their binary.
cargo vendor-filterer --manifest-path "$DESKTOP/src-tauri/Cargo.toml" \
  --platform=x86_64-unknown-linux-gnu --platform=aarch64-unknown-linux-gnu \
  --platform=x86_64-apple-darwin --platform=aarch64-apple-darwin \
  --features=tauri/custom-protocol \
  --exclude-crate-path='protoc-bin-vendored-linux-ppcle_64#bin' \
  --exclude-crate-path='protoc-bin-vendored-linux-s390_64#bin' \
  --exclude-crate-path='protoc-bin-vendored-linux-x86_32#bin' \
  --exclude-crate-path='protoc-bin-vendored-win32#bin' \
  "$DEST/src-tauri/vendor" >/dev/null 2>"$WORK/vendor-filterer.log" ||
  { cat "$WORK/vendor-filterer.log" >&2; exit 1; }
mkdir -p "$DEST/src-tauri/.cargo"
cat > "$DEST/src-tauri/.cargo/config.toml" <<'EOF'
# Builds from the crates vendored beside this file, never from crates.io.
[source.crates-io]
replace-with = "vendored-sources"

[source.vendored-sources]
directory = "vendor"
EOF

go_version="$(sed -n 's/^go //p' "$REPO/local-server/go.mod")"
rust_version="$(sed -n 's/^channel = "\(.*\)"/\1/p' "$DESKTOP/src-tauri/rust-toolchain.toml")"
cat > "$TREE/VENDORED.md" <<EOF
# Kubetail Desktop $VERSION, vendored

The source of Kubetail Desktop, with every dependency its Linux and macOS apps build from, so they
build with no network. \`apps/desktop/dist/\` is the webview, prebuilt by Kubetail's release from
\`apps/desktop/src/\`. \`local-server/vendor/\` holds the sidecar's Go modules and
\`apps/desktop/src-tauri/vendor/\` the host's crates, for Linux and macOS on x86_64 and aarch64.
\`apps/desktop/src-tauri/linux/\` holds the upstream tarballs of bubblewrap and passt, whose
versions, licenses and sources \`apps/desktop/licenses/THIRD_PARTY_NOTICES.md\` names.

On Linux it needs Go $go_version and Rust $rust_version or newer, a C compiler, make, meson, ninja,
pkg-config and the development files of WebKitGTK 4.1, GTK 3, libayatana-appindicator3, librsvg2
and libcap. Kubetail's release checks that it builds so. From \`apps/desktop/\`:

\`\`\`sh
GOTOOLCHAIN=local go run scripts/build-sidecar.go   # src-tauri/binaries/kubetail-server-<triple>
bash scripts/build-bwrap.sh                         # src-tauri/linux/bwrap
bash scripts/build-pasta.sh                         # src-tauri/linux/pasta
cd src-tauri && cargo build --release --frozen --features tauri/custom-protocol
\`\`\`

\`tauri/custom-protocol\` embeds the webview; without it the app loads a dev server's. Each build
stamps $VERSION with no flag: the sidecar's reads \`VERSION\`, the host's \`src-tauri/tauri.conf.json\`.
The app is \`src-tauri/target/release/kubetail-desktop\`. \`src-tauri/tauri.linux.conf.json\` lists
where the Linux packages install it, the sidecar, bwrap, pasta, the AppArmor profiles and the
licenses.

On macOS the sidecar and the host build by the same commands, with Xcode's command line tools in
place of the Linux libraries; bwrap and pasta are Linux's alone. Kubetail does not check this build.
EOF

# Fixed order, owners, modes and times, and no gzip timestamp, so the bytes
# depend on the commit and its dependencies alone.
mkdir -p "$out_dir"
archive="$out_dir/$NAME-vendored.tar.gz"
tar -C "$WORK" --format=gnu --sort=name --mtime=@0 \
  --owner=0 --group=0 --numeric-owner --mode=u+rwX,go+rX,go-w \
  -cf - "$NAME" | gzip -9n > "$archive"
echo "✓ $archive ($(du -h "$archive" | cut -f1))"
