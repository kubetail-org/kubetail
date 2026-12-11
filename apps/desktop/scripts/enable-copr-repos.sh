#!/usr/bin/env bash
# Enables the repositories the COPR chroot that this system stands in for
# builds kubetail-desktop with, as COPR sets them: CRB and EPEL on CentOS
# Stream, for epel-10 and rhel+epel-10, and the kubetail/rust and
# kubetail/golang COPR projects on Mageia. Fedora needs none.
# build-copr-package.sh runs it in its builder container.
#
# Usage: scripts/enable-copr-repos.sh [<root>]   (as root)
#   <root> holds the etc/os-release read and the etc/yum.repos.d written;
#   it defaults to /.
set -euo pipefail

root="${1:-/}"

# shellcheck source=/dev/null
. "$root/etc/os-release"
case "$ID" in
  centos)
    dnf install -y dnf-plugins-core epel-release
    dnf config-manager --set-enabled crb
    ;;
  mageia)
    for project in rust golang; do
      cat >"$root/etc/yum.repos.d/copr-kubetail-$project.repo" <<EOF
[copr-kubetail-$project]
name=kubetail/$project
baseurl=https://download.copr.fedorainfracloud.org/results/kubetail/$project/mageia-$VERSION_ID-\$basearch/
gpgcheck=1
gpgkey=https://download.copr.fedorainfracloud.org/results/kubetail/$project/pubkey.gpg
EOF
    done
    ;;
esac
