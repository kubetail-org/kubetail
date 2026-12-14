---
title: macOS gets the app on MacPorts, built from the vendored source
date: 2026-12-04
scope: repo
status: Accepted
amends:
  - [The updater trusts a current and a standby key](2026-11-08-the-updater-trusts-a-current-and-a-standby-key.md)
  - [Publish a vendored source archive for the build farms](2026-12-04-publish-a-vendored-source-archive-for-the-build-farms.md)
---

# macOS gets the app on MacPorts, built from the vendored source

## Context

The CLI is in MacPorts (`devel/kubetail`, `publish-cli-macports.yml`); the desktop app is not.
MacPorts builds each port from source, offline after its fetch. Each desktop release ships
`kubetail-desktop-<version>-vendored.tar.gz`, which carries the Local Server's Go modules, the host's
crates for Linux and macOS, and the prebuilt webview
([publish a vendored source archive for the build farms](2026-12-04-publish-a-vendored-source-archive-for-the-build-farms.md)).
Issue #2010.

The release's macOS app is a signed, notarized universal `.app`, built by `tauri build`, and it
updates itself: the host checks the update manifests and replaces its own bundle
([the updater trusts a current and a standby key](2026-11-08-the-updater-trusts-a-current-and-a-standby-key.md)).
MacPorts installs a port's files as root and records each one in its registry; `port upgrade`
replaces them. The Tauri CLI is a Node package and a crate that the archive does not carry.

## Decision

**An `aqua/kubetail-desktop` port**, rendered from `.github/ci-config/macports-desktop/Portfile.tmpl`
by `apps/desktop/scripts/render-macports-portfile.sh`. It fetches the vendored archive through the
`golang` PortGroup and builds with `VENDORED.md`'s commands: the Local Server with the port's Go, the
host with `port:rust` and `port:cargo`, from the archive's crates. It requires at least the Go of
`local-server/go.mod` (`go.toolchain_min`) and the Rust of `src-tauri/rust-toolchain.toml` (a
`pre-build` check, since MacPorts cannot version a dependency). It needs no Node: the webview is
prebuilt, as for the CLI's port.

**The port assembles the bundle itself**, as Tauri's bundler lays it out:
`${applications_dir}/Kubetail.app` with the host and the Local Server in `Contents/MacOS`, an
`Info.plist` with `tauri.conf.json`'s name, identifier and minimum macOS, and the icon. It signs the
bundle ad hoc, inside out. It is not notarized and has no hardened runtime, which a build installed
by MacPorts does not need.

**The host architecture by default; both with `+universal`.** The port builds the Local Server with
`GOARCH` and the host with `cargo --target` for each architecture, then joins each pair with
`lipo`. A universal build needs `rust +universal`, which carries each architecture's std.

**The port builds without the app's default `updater` feature**, and a build without it makes no
update check, so it offers no update. MacPorts owns the install: an in-app update would replace
root-owned files behind `port`, or fail to. `port upgrade` updates the app.

**Finals alone.** `publish-desktop-macports.yml` runs on a `desktop/v<x>.<y>.<z>` release, renders
the Portfile from the release's tag, lints the port, installs it, checks that the host and the
Local Server report the version, and opens a pull request on `macports/macports-ports` from
`kubetail-org/macports-ports`, as the CLI's workflow does.

## Alternatives considered

- **The app leaves updates to MacPorts when it detects a MacPorts install**, by its path or a file
  the port adds. It keeps one build, but the app would guess at its installer at run time, and the
  check needs code and tests of its own. A build switch is one line in the host, and the port
  states it.
- **Leave the updater on.** The `.app` is root-owned, so an update would ask for an administrator's
  password or fail, and one that succeeded would leave the registry naming files that changed.
- **Build the bundle with the Tauri CLI.** It would need Node, pnpm and its own crates in the
  archive, for a bundle the port can lay out in a few lines.
- **Repackage the release's signed `.dmg`.** MacPorts builds from source; the Homebrew cask already
  installs the `.dmg`.
- **Host architecture only.** Simpler, but MacPorts users who build universal ports expect
  `+universal`, and the release itself is universal.

## Consequences

- MacPorts users install with `sudo port install kubetail-desktop` and update with
  `sudo port upgrade kubetail-desktop`.
- The port's app is a different binary from the release's: MacPorts' Rust and Go, signed ad hoc.
  Its keychain items are bound to that signature, so macOS may ask again for access after an
  upgrade. Whether macOS shows its notifications unsigned is unchecked.
- The bundle's layout and `Info.plist` are written in the Portfile: a change to `tauri.conf.json`'s
  name, identifier or minimum macOS, or a new file in the bundle, needs the template changed too.
- Nothing checks the port before a release: the publish workflow's own lint and install are the
  first build. A crate missing for macOS, or a Rust in MacPorts older than the pin, fails there,
  before any pull request opens.
- The `updater` feature is on by default, so every other build keeps its updates.

## Revisit when

A build check of the port runs before each release, or MacPorts' Rust falls behind the pin for long.
