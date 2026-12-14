---
title: Publish a vendored source archive for the build farms
date: 2026-12-04
scope: repo
status: Accepted
amended_by:
  - [macOS gets the app on MacPorts, built from the vendored source](2026-12-04-macos-gets-the-app-on-macports-built-from-the-vendored-source.md)
---

# Publish a vendored source archive for the build farms

## Context

Kubetail Desktop is to be published through Launchpad, COPR and OBS. Each rebuilds the app from
source, and Launchpad does it with no network. The desktop's build pulls from three ecosystems: Go
modules for the Local Server, crates for the Rust host and pnpm packages for the webview. A farm that can
fetch none of them cannot build the app. Issue #1966.

The CLI already solves this: `release-cli.yml` attaches `kubetail-<version>-vendored.tar.gz`, the
source tree with the prebuilt web UI and `go mod vendor`, and every packager builds from that.

The desktop release attached one source asset, `kubetail-desktop-<version>-embedded-sources.tar.gz`:
the upstream tarballs of bubblewrap (LGPL-2.0-or-later) and passt (GPL-2.0-or-later), unpacked, with
the scripts that built `bwrap` and `pasta`, so the release carried the source those licenses require
([release files are named kubetail-\<product\>-\<version\>-\<os\>-\<arch\>](2026-11-08-release-files-are-named-kubetail-product-version-os-arch.md)).

## Decision

Each desktop release attaches `kubetail-desktop-<version>-vendored.tar.gz`, built by
`make build-desktop-vendored-source` (`scripts/build-vendored-source.sh`). Under
`kubetail-desktop-<version>/`, at their paths in the repo, it holds:

- the repo's `LICENSE` and every file git tracks under `apps/desktop/`;
- the prebuilt webview, `apps/desktop/dist/`, so a farm needs no Node or pnpm;
- the Local Server's Go modules, from `go work vendor`;
- the host's crates, from `cargo vendor-filterer`, for Linux and macOS on x86_64 and aarch64 with
  `tauri/custom-protocol`, and a `src-tauri/.cargo/config.toml` that builds from them. Every other
  crate is an empty stub, so `cargo build --frozen` still resolves the whole `Cargo.lock`. The protoc
  binaries of other platforms, which `protoc-bin-vendored` depends on whatever the target, are
  dropped;
- bubblewrap's and passt's pinned upstream tarballs, in `src-tauri/linux/`, which
  `build-bwrap.sh` and `build-pasta.sh` build from without fetching;
- the release's version, in its copies of `src-tauri/tauri.conf.json`, `src-tauri/Cargo.toml` and
  `src-tauri/Cargo.lock`, and in a `VERSION` file `scripts/build-server.go` reads, so the four
  commands build a host and a Local Server that report it with no flag;
- `VENDORED.md`, the toolchains and libraries the build needs and its four commands.

**It carries macOS's crates as well as Linux's**, so MacPorts, which builds the CLI from the CLI's
vendored archive, can build the macOS app from this one. Nothing checks that build yet: a MacPorts
port adds a macOS offline build beside the Linux one.

**It replaces the embedded-sources archive.** It carries bubblewrap's and passt's upstream tarballs
and the scripts that build them, which is what the licenses ask for. `licenses/THIRD_PARTY_NOTICES.md`
points at it.

The archive is reproducible. Each Linux bundle job of `release-desktop.yml` builds it, and the
release job fails unless both architectures' archives are byte-equal. `packages-desktop.yml` builds
it on each push to `main`, compares the two, and runs `scripts/check-vendored-source.sh`: in an
Ubuntu 22.04 container started with `--network none`, it builds the Local Server, bwrap, pasta and the
host from the archive, and fails unless each prints the archive's version for `--version`.

**The farms build with the toolchains this repo pins, or newer.** The check mounts the pinned Go and
Rust and runs them without rustup, as a distro's are. `Cargo.toml` declares no `rust-version`, and
the archive is not tested with an older compiler. Each farm's recipe installs a Go and a Rust at
least as new as `local-server/go.mod`'s `go` line and `src-tauri/rust-toolchain.toml`'s channel, which
`VENDORED.md` names.

The archive was 96 MB when this was written: 224 MB of Go modules and 318 MB of crates unpacked.
Linux's crates alone made 84 MB; every platform's would make about 166 MB, the Windows ones nearly
all of the difference.
Launchpad limits a PPA's total size (8 GiB by default), and neither COPR nor OBS documents a cap a
source of this size approaches.

## Alternatives considered

- **Keep both source archives.** The embedded-sources archive is small and says only what the
  licenses need, but it duplicates bwrap's and pasta's source and is a second asset to build, compare
  and name. A reader of the notices finds the source in either.
- **Build the webview in the farm.** It would need Node, pnpm and a vendored pnpm store, a fourth
  ecosystem to make offline, for output no different from the release's. The PPA, COPR and OBS accept
  a prebuilt webview, as they accept the CLI's. A distro's own archive would not.
- **Plain `cargo vendor`, every platform's crates.** About 70 MB more, nearly all of it Windows
  crates, which no one builds from: winget, Chocolatey and Scoop install the signed MSI.
- **Linux's crates alone.** 12 MB smaller, but a MacPorts port would need the archive's contents to
  change first.
- **Declare a `rust-version` and test it.** A real minimum is found by building with older compilers,
  each needing its own install, and would move with every dependency update. The farms' recipes
  install their Rust anyway.

## Consequences

- A farm builds the Linux app from one asset with no network. Its recipe adds the packaging:
  where `tauri.linux.conf.json` installs each file, and the AppArmor scripts.
- A dependency that is missing from the archive, or a build step that fetches, fails
  `packages-desktop.yml` on `main`, and the release refuses a tag on that commit.
- The release jobs need Go and `cargo-vendor-filterer`, installed from crates.io by an exact version.
- The source of bwrap and pasta now comes inside a 96 MB archive rather than a small one.
- Until a macOS offline build is checked, a crate missing for macOS shows up only when a port
  builds the archive.
- A new file the Linux build reads outside `apps/desktop/` must be added to the script, or the
  offline check fails.

## Revisit when

A farm refuses the archive's size or its prebuilt webview, or a distro's own archive packages the app.
