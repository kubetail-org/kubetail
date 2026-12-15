#!/usr/bin/env bash
# Usage: build-desktop-server.sh always|reached
#
# Builds the Local Server where the host's tauri-build looks for it:
# Tauri's externalBin bundles src-tauri/binaries/kubetail-local-server-
# <rust-host-triple>, and tauri-build fails without it, so every cargo command
# on the host builds the Local Server first. Go's build cache makes it quick when
# the Local Server did not change.
#
#   always   builds it
#   reached  builds it only when the change reaches the host
#            (scripts/lib/changed.sh), so a webview change needs no Go or Rust
#
# Either leaves the empty stub CI's host jobs make (.github/actions/stub-server)
# in place, so they need no Go. KUBETAIL_HOST_TRIPLE names the triple, else
# rustc -vV in src-tauri does.
set -euo pipefail
cd "$(dirname "$0")/.."

case "${1:-}" in
  always) ;;
  reached)
    # shellcheck source=scripts/lib/changed.sh
    . scripts/lib/changed.sh
    desktop_host_reached || exit 0
    ;;
  *)
    echo "usage: $0 always|reached" >&2
    exit 2
    ;;
esac

desktop=apps/desktop
triple=${KUBETAIL_HOST_TRIPLE:-$(cd "$desktop/src-tauri" && rustc -vV | sed -n 's/^host: //p')}
bin=$desktop/src-tauri/binaries/kubetail-local-server-$triple
case "$bin" in
  *windows*) bin=$bin.exe ;;
esac
if [ -f "$bin" ] && [ ! -s "$bin" ]; then
  echo "Built no server: $bin is the stub."
  exit 0
fi
echo "cd $desktop && go run scripts/build-server.go"
cd "$desktop"
go run scripts/build-server.go
