#!/usr/bin/env bash
# Regenerates every committed output: the protoc and gqlgen code in the Go
# modules, the CLI's copy of config/default/cli.*, the UI's __generated__/,
# and the desktop app's sidecar bindings and src/gql/. With `desktop`, it
# regenerates the desktop app's alone.
#
# The *.pb.go headers record the protoc and plugin versions, so it needs the
# protoc in setup-environment's protoc-version default, and builds the plugins
# tools/go.mod pins.
#
#   bash scripts/generate.sh [desktop]
set -euo pipefail
cd "$(dirname "$0")/.."

only="${1:-}"
case "$only" in
  "" | desktop) ;;
  *)
    echo "usage: $0 [desktop]" >&2
    exit 2
    ;;
esac

action=.github/actions/setup-environment/action.yml
want="$(awk '
  $0 == "  protoc-version:" { in_input = 1; next }
  /^  [^ ]/                 { in_input = 0 }
  in_input && /^    default:/ { gsub(/[^0-9.]/, "", $2); print $2; exit }
' "$action")"
have="$(protoc --version 2>/dev/null | awk '{ print $2 }' || true)"
if [ "$have" != "$want" ]; then
  echo "protoc ${have:-not found}, want $want (protoc-version in $action)" >&2
  exit 1
fi

bin="$(mktemp -d)"
trap 'rm -rf "$bin"' EXIT
(cd tools && go build -o "$bin/" \
  google.golang.org/protobuf/cmd/protoc-gen-go \
  google.golang.org/grpc/cmd/protoc-gen-go-grpc)
export PATH="$bin:$PATH"

# codegen <app> <script>: runs the app's codegen script after pnpm install.
# make sets PNPM_INSTALLED=1 once install-web and install-desktop have run.
codegen() {
  (
    cd "$1"
    [ "${PNPM_INSTALLED:-}" = 1 ] || pnpm install --frozen-lockfile
    pnpm "$2"
  )
}

if [ -z "$only" ]; then
  for module in libs/go-common dashboard cluster/api cli; do
    (cd "$module" && go generate ./...)
  done
  codegen apps/web graphql-codegen
fi
# The webview's codegen reads the schema the sidecar's gqlgen reads.
(cd apps/desktop/sidecar && go generate ./...)
codegen apps/desktop codegen
