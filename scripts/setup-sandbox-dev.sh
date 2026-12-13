#!/usr/bin/env bash
# Set up a Linux-native dev environment for Kubetail inside the sandbox,
# without letting its build artifacts collide with the macOS host's.
#
# The repo is bind-mounted from the macOS host, so every build output path is
# shared. Two mechanisms keep the two platforms apart:
#
#   1. Configurable output paths (Cargo's target/, the pnpm store) are pointed
#      at Linux-only directories through environment variables.
#   2. Fixed paths the tooling can't relocate (the node_modules and dist of
#      apps/web and apps/desktop) get a sandbox-only bind mount on top of
#      them. A bind mount is invisible to the host: macOS keeps its own
#      directory underneath, untouched, while the sandbox sees the Linux one.
#
# target/, node_modules and the pnpm store live on the sandbox's own overlay
# ($OVERLAY_ROOT). The host mount's directory metadata is not coherent under
# Cargo's dense writes, and node_modules is read thousands of times per test
# run, which the host mount makes slow. Every worktree shares the one target/
# and the one pnpm store. Dev builds keep line tables only, as CI's do, so
# target/ stays a fraction of the size full debug info takes. pnpm uses its global virtual store there, so each
# worktree's node_modules holds only symlinks into the store: never edit a file
# under node_modules, since every worktree shares it.
#
# dist, small and rarely read, stays on the host's disk under $BUILD_ROOT.
# dashboard/website/ is left alone: `make build-dashboard-ui` removes
# and recreates it, which a mount point would refuse, and its contents are the
# same on both platforms.
#
# The image's uv is built for 4 KiB pages and aborts on a 16 KiB-page host, so
# a uv that does not run is replaced by the PyPI build in ~/.local/bin, which
# comes first on PATH.
#
# Two rustup processes installing llvm-tools at once can leave it
# half-installed, which breaks cargo-llvm-cov until it is repaired.
#
# Idempotent: safe to re-run. Bind mounts do not survive a sandbox restart; the
# env vars (in /etc/sandbox-persistent.sh) do.

set -euo pipefail

# No-op outside the sandbox. This runs from a SessionStart hook, and the repo is
# shared with the macOS host, whose agents fire the same hook. $SANDBOX_VM_ID is
# set only inside the sandbox; the Linux check guards against a stray export.
if [ -z "${SANDBOX_VM_ID:-}" ] || [ "$(uname -s)" != "Linux" ]; then
  exit 0
fi

REPO="$(cd "$(dirname "$0")/.." && pwd)"
BUILD_ROOT="${KUBETAIL_SANDBOX_BUILD_ROOT:-$REPO/.sandbox-linux}"
OVERLAY_ROOT="${KUBETAIL_SANDBOX_OVERLAY_ROOT:-/home/agent/kubetail-build}"
PERSIST="${KUBETAIL_SANDBOX_PERSIST:-/etc/sandbox-persistent.sh}"
NODE_MODULES="$OVERLAY_ROOT/worktrees$REPO/apps/web/node_modules"
DESKTOP_NODE_MODULES="$OVERLAY_ROOT/worktrees$REPO/apps/desktop/node_modules"
PNPM_STORE="$OVERLAY_ROOT/pnpm-store"
# CI's astral-sh/setup-uv takes the latest uv, so the pin lives here.
UV_VERSION="0.13.7"
MIN_FREE_MB=2048

echo "→ build root: $BUILD_ROOT"
echo "→ overlay root: $OVERLAY_ROOT"
mkdir -p "$BUILD_ROOT/dist" "$BUILD_ROOT/desktop-dist" "$PNPM_STORE" \
  "$NODE_MODULES" "$DESKTOP_NODE_MODULES" "$OVERLAY_ROOT/target"

free_mb="$(df --output=avail -BM "$OVERLAY_ROOT" | tail -1 | tr -dc 0-9)"
if [ "$free_mb" -lt "$MIN_FREE_MB" ]; then
  echo "⚠ only ${free_mb}M free on the overlay; installs and builds may fail."
  echo "  Reclaim space with 'cargo clean', 'go clean -cache', or by deleting"
  echo "  removed worktrees' node_modules under $OVERLAY_ROOT/worktrees."
fi

# --- 1. bind mounts for paths the tooling can't relocate -------------------
# The image ships util-linux without mount and umount.
if ! command -v mount >/dev/null; then
  sudo apt-get update -qq
  sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq mount >/dev/null
fi

# A mount from any other source is replaced. Comparing device and inode tells
# whether $target already shows $src.
bind() {
  local src="$1" target="$2"
  mkdir -p "$target"
  if [ "$(stat -c %d:%i "$src")" = "$(stat -c %d:%i "$target")" ]; then
    echo "✓ $target already bind-mounted"
    return
  fi
  if mountpoint -q "$target"; then
    sudo umount "$target"
  fi
  sudo mount --bind "$src" "$target"
  echo "✓ $target bind-mounted from $src"
}
bind "$NODE_MODULES" "$REPO/apps/web/node_modules"
bind "$BUILD_ROOT/dist" "$REPO/apps/web/dist"
bind "$DESKTOP_NODE_MODULES" "$REPO/apps/desktop/node_modules"
bind "$BUILD_ROOT/desktop-dist" "$REPO/apps/desktop/dist"

# --- 2. env vars for the paths that are configurable -----------------------
# Written to the persistent env file, which is sourced before every command and
# shared by every worktree, so no value may depend on $REPO. Every line this
# script owns is dropped first, so a re-run rewrites the values rather than
# leaving an older copy above them.
#
# pnpm takes these settings from PNPM_CONFIG_* rather than pnpm-workspace.yaml,
# which is committed and shared with the host and CI, where pnpm keeps its
# default layout. In the global virtual store a package sees only the
# dependencies it declares, so one that imports an undeclared package fails
# only here. Unset PNPM_CONFIG_ENABLE_GLOBAL_VIRTUAL_STORE and reinstall to
# rule out the layout.
#
# Go is pinned to CI's version, read from setup-environment's go-version
# default. A go.mod's go line is only a minimum, and GOTOOLCHAIN=auto switches
# only upward, so a newer system go would otherwise run every check. +auto
# still upgrades if a go.mod ever requires a newer Go.
#
# -trimpath keeps each package's absolute source directory out of its compiled
# output, and so out of its build cache key: every worktree then shares Go's
# one build cache rather than filling it with a copy per worktree. Stack traces
# and coverage show module paths instead of absolute ones.
#
# protoc is pinned to setup-environment's protoc-version default, since the
# committed *.pb.go headers record it and scripts/generate.sh refuses any
# other. Debian's protobuf-compiler in /usr/bin is far older. The file is
# re-sourced by every nested bash, so the prepend skips a PATH that already
# holds the directory: a tool put ahead of it, such as a test's stub protoc,
# stays first.
ACTION="$REPO/.github/actions/setup-environment/action.yml"
action_default() {
  local version
  version="$(awk -v input="  $1:" '
    $0 == input { in_input = 1; next }
    /^  [^ ]/   { in_input = 0 }
    in_input && /^    default:/ { gsub(/[^0-9.]/, "", $2); print $2; exit }
  ' "$ACTION")"
  if [ -z "$version" ]; then
    echo "✗ no $1 default in .github/actions/setup-environment/action.yml" >&2
    return 1
  fi
  echo "$version"
}
GO_VERSION="$(action_default go-version)"
PROTOC_VERSION="$(action_default protoc-version)"
PROTOC_DIR="$OVERLAY_ROOT/protoc-$PROTOC_VERSION"

sudo touch "$PERSIST"
sudo sed -i \
  -e '/KUBETAIL_SANDBOX_ENV/d' \
  -e '/^export CARGO_TARGET_DIR=/d' \
  -e '/^export CARGO_PROFILE_DEV_DEBUG=/d' \
  -e '/^export PNPM_CONFIG_STORE_DIR=/d' \
  -e '/^export PNPM_CONFIG_ENABLE_GLOBAL_VIRTUAL_STORE=/d' \
  -e '/^export GOTOOLCHAIN=/d' \
  -e '/^export GOFLAGS=/d' \
  -e '/\/protoc-[0-9.]*\/bin:\$PATH"/d' \
  "$PERSIST"
sudo tee -a "$PERSIST" >/dev/null <<EOF
# KUBETAIL_SANDBOX_ENV — Linux build outputs kept out of the macOS host's paths, Go and protoc pinned to CI's, and Go's build cache shared across worktrees.
export CARGO_TARGET_DIR="$OVERLAY_ROOT/target"
export CARGO_PROFILE_DEV_DEBUG=line-tables-only
export PNPM_CONFIG_STORE_DIR="$PNPM_STORE"
export PNPM_CONFIG_ENABLE_GLOBAL_VIRTUAL_STORE=true
export GOTOOLCHAIN=go$GO_VERSION+auto
export GOFLAGS=-trimpath
case ":\$PATH:" in *":$PROTOC_DIR/bin:"*) ;; *) export PATH="$PROTOC_DIR/bin:\$PATH" ;; esac
EOF
echo "✓ env vars written to $PERSIST (Go pinned to $GO_VERSION, protoc to $PROTOC_VERSION)"

# --- 3. protoc at CI's version ---------------------------------------------
# Unpacked beside its final path and moved into place, so a failed download
# leaves nothing that a re-run would take for an install.
if [ -x "$PROTOC_DIR/bin/protoc" ]; then
  echo "✓ protoc $PROTOC_VERSION installed"
else
  case "$(uname -m)" in
    aarch64 | arm64) protoc_arch=aarch_64 ;;
    x86_64) protoc_arch=x86_64 ;;
    *)
      echo "✗ no protoc release for $(uname -m)" >&2
      exit 1
      ;;
  esac
  if ! command -v unzip >/dev/null; then
    sudo apt-get update -qq
    sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq unzip >/dev/null
  fi
  protoc_tmp="$(mktemp -d "$OVERLAY_ROOT/protoc-tmp.XXXXXX")"
  trap 'rm -rf "$protoc_tmp"' EXIT
  curl -fsSL -o "$protoc_tmp/protoc.zip" \
    "https://github.com/protocolbuffers/protobuf/releases/download/v$PROTOC_VERSION/protoc-$PROTOC_VERSION-linux-$protoc_arch.zip"
  unzip -q "$protoc_tmp/protoc.zip" -d "$protoc_tmp/protoc"
  rm -rf "$PROTOC_DIR"
  mv "$protoc_tmp/protoc" "$PROTOC_DIR"
  echo "✓ protoc $PROTOC_VERSION installed in $PROTOC_DIR"
fi

# --- 4. a uv that runs -----------------------------------------------------
# Checks that uv runs, not the page size, so this is a no-op once the image's
# package works. Calling a function with stderr discarded keeps bash's
# "Aborted" report for a crashing uv out of the output.
uv_runs() { uv --version >/dev/null 2>&1; }
if uv_runs 2>/dev/null; then
  echo "✓ uv runs"
else
  python3 -m pip install --user --quiet "uv==$UV_VERSION"
  hash -r
  if ! uv_runs 2>/dev/null; then
    echo "✗ uv $UV_VERSION installed in ~/.local/bin but does not run; is ~/.local/bin ahead of /usr/bin on PATH?" >&2
    exit 1
  fi
  echo "✓ uv $UV_VERSION installed in ~/.local/bin"
fi

# --- 5. llvm-tools for cargo-llvm-cov --------------------------------------
# A half-installed llvm-tools is either listed in the toolchain's components,
# so `component add` answers "up to date", or left on disk unregistered, so
# `component add` fails on a conflict. Healthy means llvm-profdata on disk and
# the component listed. Otherwise the repair deletes what the component ships
# (rustc's own libLLVM is in the sysroot's lib/, not here), drops its
# registration and installs it again. cluster/agent/ and apps/desktop/src-tauri/
# pin the same toolchain, so the calls run from either.
if command -v rustup >/dev/null 2>&1; then
  (
    cd "$REPO/cluster/agent"
    host="$(rustc -vV | sed -n 's/^host: //p')"
    rustlib="$(rustc --print sysroot)/lib/rustlib"
    profdata="$rustlib/$host/bin/llvm-profdata"
    if [ -x "$profdata" ] && grep -qx "llvm-tools-preview-$host" "$rustlib/components"; then
      echo "✓ llvm-tools installed"
    else
      rm -f "${rustlib:?}/$host"/bin/{llc,opt,llvm-*} \
        "${rustlib:?}/$host"/lib/libLLVM* \
        "${rustlib:?}/manifest-llvm-tools-preview-$host"
      sed -i "/^llvm-tools-preview-$host\$/d" "$rustlib/components"
      rustup component remove llvm-tools-preview >/dev/null 2>&1 || true
      rustup component add llvm-tools-preview
      if [ ! -x "$profdata" ]; then
        echo "✗ rustup installed llvm-tools but $profdata is missing" >&2
        exit 1
      fi
      echo "✓ llvm-tools installed in $(rustc --print sysroot)"
    fi
  )
fi

echo
echo "Done. Open a new shell (or 'source $PERSIST') to pick up the env vars."
