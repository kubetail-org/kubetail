#!/usr/bin/env bash
# Installs a Kubetail Desktop .deb or .rpm on a distro's VM, checks that the
# security module the distro ships enforces, then runs the sandbox's chains as
# the VM's own user. packages-desktop.yml runs it over SSH in each Lima VM,
# with the scripts and the package in the user's home.
#
# Usage: scripts/check-linux-sandbox.sh <selinux|apparmor> <package>
set -euo pipefail

usage="usage: check-linux-sandbox.sh <selinux|apparmor> <package>"
module="${1:?$usage}"
package="${2:?$usage}"
here="$(dirname "$0")"

# A check under a module that does not enforce proves nothing.
case "$module" in
  selinux)
    # From the kernel: openSUSE's cloud image has no getenforce.
    if [ "$(cat /sys/fs/selinux/enforce 2>/dev/null)" != 1 ]; then
      echo "SELinux is not enforcing" >&2
      exit 1
    fi
    ;;
  apparmor) ;;
  *)
    echo "$usage" >&2
    exit 2
    ;;
esac

sudo bash "$here/check-linux-package.sh" "$package"

# postinst.sh skips the profiles without failing the install, so only the
# loaded profile shows they took.
if [ "$module" = apparmor ] \
  && ! sudo grep -q '^kubetail_desktop_bwrap ' /sys/kernel/security/apparmor/profiles; then
  echo "AppArmor has not loaded kubetail_desktop_bwrap" >&2
  exit 1
fi

bash "$here/check-sandbox-chain.sh"
