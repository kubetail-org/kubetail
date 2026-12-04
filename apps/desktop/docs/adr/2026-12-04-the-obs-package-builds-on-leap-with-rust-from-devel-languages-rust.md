---
title: The OBS package builds on Leap with Rust from devel:languages:rust
date: 2026-12-04
scope: repo
status: Accepted
amends:
  - [openSUSE gets the app on OBS, built from the vendored source](2026-12-04-opensuse-gets-the-app-on-obs-built-from-the-vendored-source.md)
---

# The OBS package builds on Leap with Rust from devel:languages:rust

## Context

`home:kubetail/kubetail-desktop` builds for openSUSE Leap and Tumbleweed. Its spec requires
`rust >= <x>.<y>` from `src-tauri/rust-toolchain.toml`, which pins 1.99.1. Leap 16.0 carries no
Rust that new, so `check-packages-desktop.yml`'s `obs` job could not install the BuildRequires,
failed on every push to `main`, and blocked `release-desktop.yml`. Issue #1991.

The ADR this amends left two ways out: wait for Leap to catch up, or drop Leap for Tumbleweed.
Leap is openSUSE's stable release, and its users would lose the app's repository.

Rust is needed to build the app, not to run it: the binaries link Rust's standard library
statically. openSUSE's `devel:languages:rust` project builds each new Rust for Leap.

## Decision

Leap's repository in `home:kubetail` builds with `devel:languages:rust` on its path, so the spec's
`rust >= <x>.<y>` resolves there. Users install the package from `home:kubetail` alone; they never
add `devel:languages:rust`.

`apps/desktop/scripts/build-obs-package.sh` adds the same repository in a Leap image before it
installs the BuildRequires. `check-packages-desktop.yml`'s `obs` job builds and installs the
package in `opensuse/leap:latest` and `opensuse/tumbleweed`, on amd64 and arm64.

## Alternatives considered

- **Build for Tumbleweed alone.** Leap users would lose the repository and its `zypper up`
  updates.
- **Lower the spec's Rust floor to what Leap carries.** The app is built and tested with the
  pinned Rust alone, a crate update can raise its minimum Rust at any time, and the floor would
  stop following the pin.
- **Ship a Rust toolchain in the vendored archive.** OBS builds with the distro's toolchains, and
  a bundled compiler would add hundreds of megabytes to every release's archive.

## Consequences

- Leap users keep the app's repository and its updates.
- `home:kubetail`'s Leap repository and `build-obs-package.sh` must name the same project. The
  project's meta is kept on OBS, not in this repo.
- A Rust pin fails the `obs` job until `devel:languages:rust` builds that Rust for Leap.
- Leap's Go is still Leap's own: a Go pin newer than it fails the job until Leap catches up.

## Revisit when

A Go pin outruns Leap, or `devel:languages:rust` stops building for Leap.
