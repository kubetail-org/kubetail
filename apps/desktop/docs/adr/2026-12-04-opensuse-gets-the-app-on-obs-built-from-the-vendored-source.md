---
title: openSUSE gets the app on OBS, built from the vendored source
date: 2026-12-04
scope: repo
status: Accepted
amended_by: [The OBS package builds on Leap with Rust from devel:languages:rust](2026-12-04-the-obs-package-builds-on-leap-with-rust-from-devel-languages-rust.md)
amends:
  - [Linux ships only the .deb and the .rpm](2026-11-07-linux-ships-only-the-deb-and-the-rpm.md)
  - [Desktop pre-releases are rc.N, mapped to a version per package format](2026-11-06-desktop-pre-releases-are-rc-n-mapped-per-package-format.md)
---

# openSUSE gets the app on OBS, built from the vendored source

## Context

A desktop release ships a `.rpm` for each Linux architecture
([Linux ships only the .deb and the .rpm](2026-11-07-linux-ships-only-the-deb-and-the-rpm.md)).
Linux gets no in-app updates, so a user who installs the `.rpm` by hand never gets an update. The
CLI is on the Open Build Service as `home:kubetail/kubetail-cli`, which `publish-cli-obs.yml`
updates from `.github/ci-config/obs/`. Issue #1969.

OBS builds each package from its sources with no network. Each desktop release ships
`kubetail-desktop-<version>-vendored.tar.gz`, the source with every Go module and crate the Linux
build needs and the webview prebuilt
([publish a vendored source archive for the build farms](2026-12-04-publish-a-vendored-source-archive-for-the-build-farms.md)).

An OBS package has one version per repository, and RPM sorts `<x>.<y>.<z>` Release `0.rc.<n>`
after the previous final.

## Decision

`home:kubetail/kubetail-desktop` builds the app from the vendored archive for openSUSE Leap and
Tumbleweed, on `x86_64` and `aarch64`. It sits in the CLI's project, so a user who added
`home:kubetail` for the CLI installs it with `zypper install kubetail-desktop`. Fedora is left to
COPR.

- **Its spec and `_service` are templates in `.github/ci-config/obs/kubetail-desktop/`**, beside
  the CLI's in `obs/kubetail-cli/`. `apps/desktop/scripts/render-obs-package.sh` renders them. The
  `_service` downloads the release's vendored archive and checks its SHA-256.
- **The spec installs the files of the release's `.rpm`, at its paths**, from `VENDORED.md`'s
  commands, and owns the directories no openSUSE package does. RPM requires the libraries the
  programs link by soname; the spec adds the tray's `libayatana-appindicator3.so.1`, which the app
  loads at run time.
- **BuildRequires name capabilities, not package names**: `pkgconfig(webkit2gtk-4.1)`,
  `golang(API) >= <x>.<y>`, `rust >= <x>.<y>`. The render script reads Go's and Rust's
  `<x>.<y>` from `local-server/go.mod` and `src-tauri/rust-toolchain.toml`, so the spec follows the pins.
- **OBS takes finals alone.** `publish-desktop-obs.yml` publishes on a `desktop/v<x>.<y>.<z>`
  release and rejects any other version, as `publish-desktop-aur.yml` does. The render script still
  maps a prerelease `<x>.<y>.<z>-<pre>` to Release `0.<pre>`, as the `.rpm` maps an rc, so CI
  builds each commit's `0.0.0-g<sha>`.
- **The spec is OBS's alone.** A COPR spec for Fedora can share the render script and the file
  list when it comes.

`packages-desktop.yml` builds the package from each commit's archive with
`apps/desktop/scripts/build-obs-package.sh`: in `opensuse/leap:latest`, on amd64 and arm64, it
installs the spec's BuildRequires, then runs `rpmbuild -bb` with `--network none`. The job fails
when the package's files differ from the CI `.rpm`'s, and installs it in a fresh container with
`check-linux-package.sh`.

## Alternatives considered

- **Publish rcs too.** An rc would replace the final every user of the repository installs.
- **Repackage the release's `.rpm` on OBS.** OBS builds from source; a binary-only package is
  against openSUSE's practice and gains nothing the release's `.rpm` does not give.
- **Name BuildRequires by openSUSE package** (`webkit2gtk3-devel`, `go1.26`). Names change between
  Leap and Tumbleweed and with each Go release; pkgconfig and API capabilities do not.
- **One spec for OBS and COPR now.** COPR has no desktop package yet, and the two distros' macros
  and package names differ; sharing waits for a second user.

## Consequences

- openSUSE users install the app from the `home:kubetail` repository and update it with
  `zypper up`.
- A file added to `tauri.linux.conf.json`'s `rpm` files fails `packages-desktop.yml` until the
  spec installs it too.
- A Go or Rust pin newer than Leap carries fails the `obs` job, and so blocks a release, until Leap
  catches up or the job and the package drop Leap for Tumbleweed.
- `opensuse/leap:latest` moves to each new Leap, and the job gates `release-desktop.yml`.
- OBS builds with openSUSE's toolchains and libraries, so the binary differs from the one CI
  built. The `obs` job is what tests it before a release.
- openSUSE users get no rc.

## Revisit when

COPR gets a desktop package, or users ask for rcs on OBS.
