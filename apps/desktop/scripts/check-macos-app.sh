#!/bin/sh
# Usage: check-macos-app.sh <Kubetail.app> <team-id>
#
# Fails unless the signed app's two binaries carry the identities Kubetail
# pins, on every architecture of the universal build:
#
# - The Local Server meets its designated requirement: identifier kubetail-local-server
#   under an Apple-issued certificate of team-id, embedded in each slice in
#   Developer ID's default form. Each Keychain item trusts the Local Server by that
#   requirement, so a change would prompt every user for every item after the
#   update.
# - Each slice of the Local Server runs on the bundle's minimum macOS
#   (LSMinimumSystemVersion): cgo's link otherwise stamps the build machine's.
# - The host meets the requirement the Local Server checks every connection
#   against (hostRequirement in local-server/internal/lib/ipc/hostcheck.go), or
#   the Local Server would refuse it.
#
# release-desktop.yml runs it on the signed bundle.
set -eu

if [ "$#" -ne 2 ]; then
  echo "usage: check-macos-app.sh <Kubetail.app> <team-id>" >&2
  exit 2
fi
app=$1
team=$2
if [ -z "$team" ]; then
  echo "no Team ID to pin: set the variable APPLE_DEVELOPER_TEAM_ID" >&2
  exit 1
fi
server=$app/Contents/MacOS/kubetail-local-server

# verify <path> <requirement> <what>: fails unless every architecture of path
# meets the requirement.
verify() {
  if ! codesign --verify --strict --all-architectures --verbose=2 -R "=$2" "$1"; then
    echo "$1 does not meet its requirement: $3" >&2
    exit 1
  fi
}

verify "$server" "identifier \"kubetail-local-server\" and anchor apple generic and certificate leaf[subject.OU] = \"$team\"" \
  "not kubetail-local-server signed by team $team, so every Keychain item would prompt after the update"
verify "$app" "anchor apple generic and identifier \"com.kubetail.desktop\" and certificate leaf[subject.OU] = \"$team\"" \
  "not com.kubetail.desktop signed by team $team, so the server would refuse it"

minimum=$(plutil -extract LSMinimumSystemVersion raw "$app/Contents/Info.plist")
# The designated requirement in Developer ID's default form, quotes and
# comments dropped.
designated="identifier kubetail-local-server and anchor apple generic and certificate 1[field.1.2.840.113635.100.6.2.6] and certificate leaf[field.1.2.840.113635.100.6.1.13] and certificate leaf[subject.OU] = $team"
for arch in arm64 x86_64; do
  dr=$(codesign -d -r- --arch "$arch" "$server" 2>&1 | sed -n 's/^designated => //p' | sed 's|/\* exists \*/||g; s/"//g; s/  */ /g; s/ *$//')
  if [ "$dr" != "$designated" ]; then
    echo "$server ($arch) has designated requirement '${dr:-none}', not '$designated'" >&2
    exit 1
  fi
  minos=$(vtool -arch "$arch" -show-build "$server" | awk '$1 == "minos" { print $2; exit }')
  # Newer when a component, compared numerically from the left, is greater.
  if awk -v a="${minos:-unknown}" -v b="$minimum" 'BEGIN {
    if (a == "unknown") exit 0
    n = split(a, x, "."); m = split(b, y, ".")
    for (i = 1; i <= (n > m ? n : m); i++) {
      if (x[i] + 0 > y[i] + 0) exit 0
      if (x[i] + 0 < y[i] + 0) exit 1
    }
    exit 1
  }'; then
    echo "$server ($arch) needs macOS ${minos:-unknown}, newer than the bundle's minimum, $minimum" >&2
    exit 1
  fi
done
echo "$app: server and host signed by team $team; each server slice has its pinned designated requirement and runs on macOS $minimum"
