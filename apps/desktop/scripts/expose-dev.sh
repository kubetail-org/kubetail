#!/usr/bin/env bash
# Expose the Kubetail dev server from the sbx sandbox to the host.
# Run this on your macOS host, not inside the sandbox.
#
# Usage:
#   ./scripts/expose-dev.sh <sandbox-name> [port]
#   ./scripts/expose-dev.sh claude-kubetail 24431
#
# The port is the one `pnpm tauri:dev` prints ("dev server on port N"), or
# 1420, a bare `pnpm tauri dev`'s. It is published on the same host port.

set -euo pipefail

SANDBOX="${1:-}"
PORT="${2:-1420}"

if [[ -z "$SANDBOX" || ! "$PORT" =~ ^[0-9]+$ ]]; then
  echo "Usage: $0 <sandbox-name> [port]" >&2
  exit 1
fi

echo "Publishing port $PORT for sandbox: $SANDBOX"
sbx port publish "$SANDBOX" "$PORT:$PORT"

echo ""
echo "Dev server available at: http://localhost:$PORT"
