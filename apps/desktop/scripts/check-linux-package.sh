#!/usr/bin/env bash
# Installs a Kubetail Desktop .deb, .rpm or .pkg.tar.zst with the distro's
# own package manager, so its dependencies resolve as a user's would, then
# fails when any installed program links a library the system lacks. Given
# a channel's id, the package must install the marker that holds it, a line
# of mode 0644; given `release`, the release's own package must install none.
# check-channels-desktop.yml gives neither: a published package may predate
# the marker. check-builds-desktop.yml runs it as root in each distro's
# container, and check-linux-sandbox.sh in each VM.
#
# Usage: scripts/check-linux-package.sh <package> [<channel>|release]
#   <package> is a .deb, a .rpm or a .pkg.tar.zst; <channel> is the id a
#   channel's package installs, as ppa:kubetail/kubetail.
set -euo pipefail

usage="usage: check-linux-package.sh <package> [<channel>|release]"
package="${1:?$usage}"
channel="${2:-}"
# apt-get reads a file only from a path that starts with ./ or /; it takes
# dir/file.deb for a package named dir at release /file.deb.
case "$package" in
  /* | ./*) ;;
  *) package="./$package" ;;
esac

if command -v apt-get >/dev/null; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update
  apt-get install -y "$package"
elif command -v dnf >/dev/null; then
  dnf install -y "$package"
  command -v ldd >/dev/null || dnf install -y /usr/bin/ldd
elif command -v zypper >/dev/null; then
  # The package is built here, not signed by a repository.
  zypper --non-interactive install --allow-unsigned-rpm "$package"
  command -v ldd >/dev/null || zypper --non-interactive install /usr/bin/ldd
elif command -v pacman >/dev/null; then
  # Arch supports no partial upgrade: the dependencies resolve against a
  # synced, upgraded system.
  pacman -Syu --noconfirm
  pacman -U --noconfirm "$package"
else
  echo "no apt-get, dnf, zypper or pacman here" >&2
  exit 1
fi

status=0
for program in \
  /usr/bin/kubetail-desktop \
  /usr/bin/kubetail-server \
  /usr/lib/kubetail-desktop/bwrap \
  /usr/lib/kubetail-desktop/pasta; do
  if [ ! -x "$program" ]; then
    echo "$program: not installed" >&2
    status=1
    continue
  fi
  # The Local Server is static Go, so ldd says "not a dynamic executable" and
  # exits nonzero; only a missing library fails the check.
  links="$(ldd "$program" 2>&1 || true)"
  if missing="$(grep 'not found' <<<"$links")"; then
    echo "$program links what this system lacks:" >&2
    echo "$missing" >&2
    status=1
  fi
done

marker=/usr/lib/kubetail-desktop/install-channel
case "$channel" in
  "") ;;
  release)
    if [ -e "$marker" ]; then
      echo "$marker: a release package installs no channel marker" >&2
      status=1
    fi
    ;;
  *)
    # The x keeps the line's newline from the command substitution.
    if [ "$(stat -c %a "$marker" 2>/dev/null)" != 644 ] ||
      [ "$(cat "$marker" 2>/dev/null && echo x)" != "$channel"$'\n'x ]; then
      echo "$marker: not a mode-0644 file holding the line $channel" >&2
      status=1
    fi
    ;;
esac
exit "$status"
