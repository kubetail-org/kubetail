#!/usr/bin/env bash
# Installs kubetail-desktop with Chocolatey, from <source>, a directory holding
# a packed .nupkg, or else from the community repository. Then checks that
# Windows records the MSI at the version Chocolatey installed, that the app
# starts, and that the uninstall removes it. publish-desktop-chocolatey.yml
# runs it on the package it is about to push, check-builds-desktop.yml on
# main's.
#
# Windows alone, in Git Bash, as an administrator.
#
# Usage: scripts/check-chocolatey-package.sh [<source>]
set -euo pipefail

usage="usage: check-chocolatey-package.sh [<source>]"
if [ $# -gt 1 ]; then
  echo "$usage" >&2
  exit 1
fi
source_args=()
if [ $# -eq 1 ]; then
  if [ ! -d "$1" ]; then
    echo "not a directory: $1" >&2
    exit 1
  fi
  source_args=(--source "$(cygpath -w "$(cd "$1" && pwd)")")
fi

# The DisplayVersion of each installed program named Kubetail: the MSI's
# version.
msi_versions() {
  powershell -NoProfile -Command \
    'Get-ItemProperty "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*" | Where-Object DisplayName -eq "Kubetail" | ForEach-Object DisplayVersion' |
    tr -d '\r'
}

choco install kubetail-desktop "${source_args[@]}" --yes --no-progress

# One line, kubetail-desktop|<version>.
package_version="$(choco list kubetail-desktop --exact --limit-output | tr -d '\r' |
  awk -F '|' '$1 == "kubetail-desktop" {print $2}')"
msi_version="$(msi_versions)"
echo "Chocolatey installed kubetail-desktop $package_version; Windows records Kubetail $msi_version"
if [ -z "$package_version" ] || [ "$msi_version" != "$package_version" ]; then
  echo "the installed MSI is not the package's version" >&2
  exit 1
fi

# The host spawns Local-Server in its setup, so a running Local-Server means the
# app started.
dir="$(cygpath -u "$PROGRAMFILES")/Kubetail"
# The published 0.1.0 MSI shipped Local-Server under its former name.
server=kubetail-local-server.exe
if [ ! -f "$dir/$server" ] && [ -f "$dir/kubetail-sidecar.exe" ]; then
  server=kubetail-sidecar.exe
fi
mapfile -t apps < <(find "$dir" -maxdepth 1 -iname '*.exe' ! -iname "$server")
if [ "${#apps[@]}" -ne 1 ]; then
  echo "expected one app binary in $dir, found: ${apps[*]}" >&2
  exit 1
fi
"${apps[0]}" &
app=$!
deadline=$((SECONDS + 60))
until tasklist //FI "IMAGENAME eq $server" //FO CSV //NH | grep -Fi "$server" >/dev/null; do
  if ! kill -0 "$app" 2>/dev/null; then
    echo "the app exited before it started its server" >&2
    exit 1
  fi
  if [ "$SECONDS" -gt "$deadline" ]; then
    echo "the app started no server within 60s" >&2
    exit 1
  fi
  sleep 0.5
done
echo "the app started its server"
# taskkill fails when one process in the tree cannot be ended, such as one
# already exiting; the wait below still waits for the app.
taskkill //F //T //IM "$(basename "${apps[0]}")" || true
taskkill //F //IM "$server" || true
wait "$app" || true

choco uninstall kubetail-desktop --yes --no-progress
if [ -n "$(msi_versions)" ]; then
  echo "Kubetail is still installed" >&2
  exit 1
fi
