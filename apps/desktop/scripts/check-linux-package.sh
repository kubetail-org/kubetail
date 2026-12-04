#!/usr/bin/env bash
# Installs a Kubetail Desktop .deb, .rpm or .pkg.tar.zst with the distro's
# own package manager, so its dependencies resolve as a user's would, then
# fails when any installed program links a library the system lacks.
# check-packages-desktop.yml runs it as root in each distro's container, and
# check-linux-sandbox.sh in each VM.
#
# Usage: scripts/check-linux-package.sh <package>   (a .deb, a .rpm or a .pkg.tar.zst)
set -euo pipefail

package="${1:?usage: check-linux-package.sh <package>}"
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
  /usr/bin/kubetail-sidecar \
  /usr/lib/kubetail-desktop/bwrap \
  /usr/lib/kubetail-desktop/pasta; do
  if [ ! -x "$program" ]; then
    echo "$program: not installed" >&2
    status=1
    continue
  fi
  # The sidecar is static Go, so ldd says "not a dynamic executable" and
  # exits nonzero; only a missing library fails the check.
  links="$(ldd "$program" 2>&1 || true)"
  if missing="$(grep 'not found' <<<"$links")"; then
    echo "$program links what this system lacks:" >&2
    echo "$missing" >&2
    status=1
  fi
done
exit "$status"
