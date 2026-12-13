#!/usr/bin/env bash
# Builds the CLI's MacPorts port from a vendored source archive and checks it:
# installs MacPorts if it is missing, renders the Portfile with
# render-macports-portfile.sh into a local ports tree, then runs `port lint`,
# `port test` and `port install` on it and checks `kubetail --version` and
# that `kubetail version` names macports:kubetail.
# check-builds-cli.yml runs it on main's archive, and publish-cli-macports.yml
# on the release's, with --since, as check-install-channel.sh takes it, so a
# republished release that predates the version command still passes.
#
# The archive goes into MacPorts' distfiles, so the port builds without
# fetching it from a release. For a CI runner: it installs MacPorts and the
# port system-wide and puts the local tree first in sources.conf.
#
# Usage: cli/scripts/check-macports-port.sh [--since <version>] <version> <archive>
#   (needs macOS 26, the MacPorts release it installs, and sudo)
set -euo pipefail

usage="usage: check-macports-port.sh [--since <version>] <version> <archive>"
since=()
if [ "${1:-}" = --since ]; then
  since=(--since "${2?$usage}")
  shift 2
fi
version="${1:?$usage}"
archive="${2:?$usage}"
scripts_dir="$(cd "$(dirname "$0")" && pwd)"
archive="$(cd "$(dirname "$archive")" && pwd)/$(basename "$archive")"
export PATH="/opt/local/bin:/opt/local/sbin:$PATH"

if ! command -v port >/dev/null; then
  pkg="$(mktemp -d)/MacPorts.pkg"
  curl -fsSL -o "$pkg" https://github.com/macports/macports-base/releases/download/v2.11.6/MacPorts-2.11.6-26-Tahoe.pkg
  printf 'Agree\n' | sudo installer -pkg "$pkg" -target /
fi

# Under /private/tmp: MacPorts' build user cannot read a runner's workspace or
# a per-user temporary directory.
tree="$(mktemp -d /private/tmp/macports-ports.XXXXXX)"
chmod 755 "$tree"
mkdir -p "$tree/devel/kubetail"
bash "$scripts_dir/render-macports-portfile.sh" "$version" "$archive" >"$tree/devel/kubetail/Portfile"
(cd "$tree" && portindex)
# First, so `kubetail` names this port and not the default tree's.
sources=/opt/local/etc/macports/sources.conf
{ echo "file://$tree"; cat "$sources"; } >"$tree/sources.conf"
sudo cp "$tree/sources.conf" "$sources"

# port distfiles prints "[<distfile>] <path>" for each distfile.
distfile="$(port distfiles kubetail | awk -v name="[$(basename "$archive")]" '$1 == name {print $2}')"
if [ -z "$distfile" ]; then
  echo "port distfiles names no $(basename "$archive")" >&2
  exit 1
fi
sudo mkdir -p "$(dirname "$distfile")"
sudo install -m 0644 "$archive" "$distfile"

lint="$(port lint kubetail 2>&1)" || {
  printf '%s\n' "$lint"
  exit 1
}
printf '%s\n' "$lint"
if ! grep -Fq "0 errors and 0 warnings found" <<<"$lint"; then
  echo "port lint did not report \"0 errors and 0 warnings found\"" >&2
  exit 1
fi

sudo port -N test kubetail
sudo port -N install kubetail

expected="kubetail version $version"
actual="$(/opt/local/bin/kubetail --version)"
echo "$actual"
if [ "$actual" != "$expected" ]; then
  echo "expected \"$expected\" but got \"$actual\"" >&2
  exit 1
fi
sh "$scripts_dir/check-install-channel.sh" ${since[@]+"${since[@]}"} macports:kubetail /opt/local/bin/kubetail
