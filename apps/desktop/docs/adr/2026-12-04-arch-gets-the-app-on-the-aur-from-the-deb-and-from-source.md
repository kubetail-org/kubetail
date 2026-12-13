---
title: Arch gets the app on the AUR, from the .deb and from source
date: 2026-12-04
scope: repo
status: Accepted
amends:
  - [Linux ships only the .deb and the .rpm](2026-11-07-linux-ships-only-the-deb-and-the-rpm.md)
  - [Desktop pre-releases are rc.N, mapped to a version per package format](2026-11-06-desktop-pre-releases-are-rc-n-mapped-per-package-format.md)
---

# Arch gets the app on the AUR, from the .deb and from source

## Context

A desktop release ships a `.deb` and an `.rpm` for each Linux architecture
([Linux ships only the .deb and the .rpm](2026-11-07-linux-ships-only-the-deb-and-the-rpm.md)).
Neither installs on Arch. Linux gets no in-app updates, so a user's channel is also how they
update. The CLI is on the AUR as `kubetail-bin`, which repackages the release's binary, and
`kubetail-cli`, which builds from the release's vendored source. Their templates are in
`.github/ci-config/aur/`, and `publish-cli-aur.yml` pushes them. Issue #1964.

The AUR names a package that builds from a release's source `<name>`, and one that repackages
prebuilt binaries `<name>-bin`. Projects commonly publish both, and some users install only the
first.

Each desktop release also ships `kubetail-desktop-<version>-vendored.tar.gz`, the source with
every Go module and crate the Linux build needs and the webview prebuilt
([publish a vendored source archive for the build farms](2026-12-04-publish-a-vendored-source-archive-for-the-build-farms.md)).

The `.deb` carries AppArmor profiles for bwrap and pasta, which `postinst.sh` loads where AppArmor
runs with abi 4.0. Ubuntu 23.10 and 24.04 need them because they restrict unprivileged user
namespaces. Arch runs no AppArmor by default and restricts none.

pacman's `pkgver` cannot hold a `-`, so `<x>.<y>.<z>-rc.<n>` is not a pkgver.

## Decision

Two AUR packages, for `x86_64` and `aarch64`, install the same files: the `.deb`'s, without the
AppArmor profiles and their license, and with no `.install` hook. Each provides
`kubetail-desktop`, so they conflict. Their templates are in `.github/ci-config/aur/<package>/`,
and their `depends=` are the same: the Arch package of each library the four programs link, and
the tray's `libayatana-appindicator`, which the app loads at run time.

- **`kubetail-desktop-bin` repackages the release's `.deb`.** `package()` extracts its files
  unchanged, with `!strip`, so bwrap and pasta stay at `/usr/lib/kubetail-desktop/`.
- **`kubetail-desktop` builds from the vendored source archive**, by `VENDORED.md`'s commands, with
  Arch's `go` and `cargo`. The webview comes prebuilt in the archive, so the build needs no Node or
  pnpm. `package()` installs each file at the `.deb`'s path, the desktop entry as Tauri renders it.

The AUR takes finals alone. `publish-desktop-aur.yml` publishes both on a `desktop/v<x>.<y>.<z>`
release and rejects any other version, as `publish-desktop-updates.yml` does. There is no pkgver
mapping for an rc.

`packages-desktop.yml` builds both packages from each commit's `.deb` and vendored archive with
`apps/desktop/scripts/build-aur-package.sh`, then installs each in a fresh `archlinux:latest`
container with `check-linux-package.sh`, which fails on a library `ldd` cannot find. It fails when
the two packages' file lists differ, and the script fails when a `.SRCINFO` template is not what
`makepkg --printsrcinfo` prints for its PKGBUILD.

## Alternatives considered

- **Ship the profiles with an `.install` hook that loads them as `postinst.sh` does.** It would
  serve the few Arch users who turn AppArmor on, but Arch restricts no user namespaces, so the
  sandbox runs without them, and the hook would be a second copy of `postinst.sh` to keep in step.
- **Map `<x>.<y>.<z>-rc.<n>` to pkgver `<x>.<y>.<z>rc<n>`**, which `vercmp` sorts before the final.
  An AUR package has one version, so an rc would replace the final every user installs.
- **`kubetail-desktop-bin` alone.** It is the smaller package to keep, but leaves out the users who
  install only what builds from source.
- **Build the webview in `kubetail-desktop` too**, with Node and pnpm, so nothing in it is
  prebuilt. It would differ from the build the vendored archive's offline check tests, and add a
  fourth toolchain to the user's build.
- **Install the source package's licenses in `/usr/share/licenses/kubetail-desktop/`**, as Arch's
  guidelines suggest. The two packages would then install different files, and the check that
  their lists are equal would need an exception.
- **A tarball or AppImage built for Arch.** A new release file and a build for one channel, where
  the `.deb` already holds every file the package needs.

## Consequences

- Arch users install either package with an AUR helper and update with it.
- The `.deb`'s file layout is both packages': a change to `tauri.linux.conf.json`'s `deb` files
  reaches `kubetail-desktop-bin` alone, and fails `packages-desktop.yml` until `kubetail-desktop`'s
  `package()` installs the same. A new file under `usr/lib/kubetail-desktop/apparmor/` is dropped
  from the `-bin` package and not installed by the source one.
- The desktop entry is written twice, by Tauri from `kubetail-desktop.desktop` and in the source
  package's `package()`. The file-list check catches a missing entry, not a changed line.
- A library the app newly links needs its Arch package in both `depends=`; the `aur` job of
  `packages-desktop.yml` fails until it is there.
- `kubetail-desktop` takes as long to build as the app's release build, on the user's machine.
- `packages-desktop.yml` runs the sandbox's chains in an Arch Lima VM with `kubetail-desktop`, whose
  bwrap and pasta `makepkg` compiles with Arch's toolchain and flags. Arch confines them with no
  security module, so `check-linux-sandbox.sh` checks there that unprivileged user namespaces are
  allowed. `-bin`'s programs are the `.deb`'s, which the other legs run.
- `archlinux:latest` and Lima's `archlinux` template are rolling images, and the jobs that use them
  gate `release-desktop.yml`: a break that is not ours blocks a release until it is fixed or the leg
  is removed.
- The image is amd64 alone, so neither `aarch64` package is built or installed in CI.
- Arch users get no rc.

## Revisit when

Arch users ask for the AppArmor profiles, or the desktop needs testers on the AUR before a final.
