#!/usr/bin/env bash
# Builds kubetail-desktop's MacPorts port from a vendored source archive and
# checks it: installs MacPorts if it is missing, renders the Portfile with
# render-macports-portfile.sh, runs `port lint` and `port install` with the
# given variants, then checks that Kubetail.app's host and Local-Server each print
# the version, carry the architectures built, and pass `codesign --verify`.
# check-builds-desktop.yml runs it on main's archive, and
# publish-desktop-macports.yml on the release's.
#
# The archive goes into MacPorts' distfiles, so the port builds without
# fetching it from a release. For a CI runner: it installs MacPorts and the
# port system-wide.
#
# Usage: scripts/check-macports-port.sh <version> <archive> [+universal]
#   (needs macOS 26, the MacPorts release it installs, and sudo)
set -euo pipefail

usage="usage: check-macports-port.sh <version> <archive> [+universal]"
version="${1:?$usage}"
archive="${2:?$usage}"
variants="${3:-}"
case "$variants" in
  "") archs="$(uname -m)" ;;
  +universal) archs="x86_64 arm64" ;;
  *)
    echo "$usage" >&2
    exit 1
    ;;
esac
scripts_dir="$(cd "$(dirname "$0")" && pwd)"
archive="$(cd "$(dirname "$archive")" && pwd)/$(basename "$archive")"
export PATH="/opt/local/bin:/opt/local/sbin:$PATH"

if ! command -v port >/dev/null; then
  pkg="$(mktemp -d)/MacPorts.pkg"
  curl -fsSL -o "$pkg" https://github.com/macports/macports-base/releases/download/v2.11.6/MacPorts-2.11.6-26-Tahoe.pkg
  printf 'Agree\n' | sudo installer -pkg "$pkg" -target /
fi

# Under /private/tmp: MacPorts' build user cannot read a runner's workspace or
# a per-user temporary directory. port runs on the Portfile in its working
# directory, which port lint wants at <category>/<name>.
tree="$(mktemp -d /private/tmp/macports-ports.XXXXXX)"
chmod 755 "$tree"
port_dir="$tree/aqua/kubetail-desktop"
mkdir -p "$port_dir"
bash "$scripts_dir/render-macports-portfile.sh" "$version" "$archive" >"$port_dir/Portfile"
cd "$port_dir"

# port distfiles prints "[<distfile>] <path>" for each distfile.
distfile="$(port distfiles | awk -v name="[$(basename "$archive")]" '$1 == name {print $2}')"
if [ -z "$distfile" ]; then
  echo "port distfiles names no $(basename "$archive")" >&2
  exit 1
fi
sudo mkdir -p "$(dirname "$distfile")"
sudo install -m 0644 "$archive" "$distfile"

lint="$(port lint 2>&1)" || {
  printf '%s\n' "$lint"
  exit 1
}
printf '%s\n' "$lint"
if ! grep -Fq "0 errors and 0 warnings found" <<<"$lint"; then
  echo "port lint did not report \"0 errors and 0 warnings found\"" >&2
  exit 1
fi

# shellcheck disable=SC2086 # no variants is no argument
if ! sudo port -N install $variants; then
  tail -n 200 "$(port logfile)"
  exit 1
fi

app=/Applications/MacPorts/Kubetail.app
for bin in "$app/Contents/MacOS/kubetail-desktop" "$app/Contents/MacOS/kubetail-local-server"; do
  actual="$("$bin" --version)"
  echo "$bin: $actual"
  if [ "$actual" != "$version" ]; then
    echo "expected \"$version\" from $bin but got \"$actual\"" >&2
    exit 1
  fi
  for arch in $archs; do
    if ! lipo "$bin" -verify_arch "$arch"; then
      echo "$bin has no $arch: $(lipo -archs "$bin")" >&2
      exit 1
    fi
  done
done
codesign --verify --deep --strict --verbose=2 "$app"
