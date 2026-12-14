---
title: Gentoo gets the app in GURU, from the .deb and from source
date: 2026-12-04
scope: repo
status: Accepted
amends:
  - [Linux ships only the .deb and the .rpm](2026-11-07-linux-ships-only-the-deb-and-the-rpm.md)
---

# Gentoo gets the app in GURU, from the .deb and from source

## Context

A desktop release ships a `.deb` and an `.rpm` for each Linux architecture
([Linux ships only the .deb and the .rpm](2026-11-07-linux-ships-only-the-deb-and-the-rpm.md)).
Neither installs on Gentoo. Linux gets no in-app updates, so a user's channel is also how they
update. The CLI is in GURU, Gentoo's user repository, as `dev-util/kubetail`, which builds from the
release's vendored source; `publish-cli-guru.yml` opens a pull request on `gentoo/guru` for each
final. Issue #2011.

Gentoo names a package that builds from source `<name>`, and one that repackages prebuilt binaries
`<name>-bin`. Gentoo users often prefer the first. GURU's ebuilds take the testing keywords alone,
so users accept them per package in `package.accept_keywords`.

Each desktop release also ships `kubetail-desktop-<version>-vendored.tar.gz`, the source with
every Go module and crate the Linux build needs and the webview prebuilt
([publish a vendored source archive for the build farms](2026-12-04-publish-a-vendored-source-archive-for-the-build-farms.md)).
Its build needs the Go and Rust it pins, or newer. Gentoo carries both, Go on the testing keywords.

The `.deb` carries Kubetail's own bwrap and pasta at `/usr/lib/kubetail-desktop/`, and AppArmor
profiles for them that only Ubuntu 23.10 and 24.04 need. Gentoo restricts no unprivileged user
namespaces.

## Decision

Two GURU packages, on `~amd64` and `~arm64`, install the same files outside `/usr/share/doc`: the
`.deb`'s, without the AppArmor profiles and their license. Each blocks the other. Their `RDEPEND`
names the Gentoo package of each library the four programs link, and the tray's
`libayatana-appindicator`, as the AUR packages' `depends=` do. Neither names `sys-apps/bubblewrap`
or `net-misc/passt`: the app runs its own.

- **`dev-util/kubetail-desktop-bin` repackages the release's `.deb`.** Its ebuild,
  `.github/ci-config/guru/kubetail-desktop-bin/kubetail-desktop-bin.ebuild`, names no version:
  Portage reads it from the file name, and the Manifest holds the checksums. `src_install` copies
  the `.deb`'s files unchanged, with `strip` restricted.
- **`dev-util/kubetail-desktop` builds from the vendored source archive**, by `VENDORED.md`'s
  commands, with `cargo.eclass` reading the archive's crates and `go-env.eclass` setting Go's
  environment. `apps/desktop/scripts/render-guru-ebuild.sh` renders it from
  `.github/ci-config/guru/kubetail-desktop/kubetail-desktop.ebuild.tmpl`, with the Go of the
  archive's `local-server/go.mod` in `BDEPEND` and the Rust of its `rust-toolchain.toml` in
  `RUST_MIN_VER`. `src_install` puts each file at the `.deb`'s path, the docs where Gentoo puts them.

`publish-desktop-guru.yml` adds each package's ebuild and Manifest entries to a clone of GURU's
`dev` branch on a `desktop/v<x>.<y>.<z>` release, keeps the newest three, runs `pkgcheck scan` and
opens a draft pull request per package from the maintainer's fork, as `publish-cli-guru.yml` does.

`check-builds-desktop.yml` installs both from each commit's `.deb` and vendored archive on
`gentoo/stage3`, amd64 and arm64, with `apps/desktop/scripts/check-guru-package.sh`. pkgcheck scans
each, emerge installs each, each program must find every library it links, and the two must install
the same files outside `/usr/share/doc`. Emerge takes the dependencies from Gentoo's signed binary
package host, on the desktop profile, and only the two packages and Go take the testing keyword.

## Alternatives considered

- **`kubetail-desktop-bin` alone.** It is the smaller package to keep, but leaves out the users who
  install only what builds from source.
- **The source package alone.** It takes as long to build as the app's release build, on the
  user's machine, and needs Go from the testing keywords.
- **Depend on `sys-apps/bubblewrap` and `net-misc/passt`** and point the app at the system's. The
  app finds them at `/usr/lib/kubetail-desktop/`, and the `.deb`'s are the versions every other
  package's check runs.
- **Ship the AppArmor profiles.** Gentoo restricts no user namespaces, so the sandbox runs without
  them, and loading them would need a second copy of `postinst.sh` in `pkg_postinst`.
- **Build the dependencies from source in the check.** WebKitGTK alone takes hours on a hosted
  runner.

## Consequences

- Gentoo users install either package with `emerge` and update with it, on finals alone.
- The `.deb`'s file layout is both packages': a change to `tauri.linux.conf.json`'s `deb` files
  reaches `-bin` alone, and fails the `guru` job until the source ebuild's `src_install` installs
  the same. A new file under `usr/lib/kubetail-desktop/apparmor/` is installed by `-bin` until its
  `src_install` drops it.
- The desktop entry is written three times: by Tauri, in the AUR's `package()` and in the source
  ebuild. The file-list check catches a missing entry, not a changed line.
- A library the app newly links needs its Gentoo package in both ebuilds; the `guru` job fails until
  it is there.
- `gentoo/stage3` and the binary package host move with Gentoo: a break that is not ours shows in
  the daily check until it is fixed or the leg is removed.
- The check's `.deb` stands in for both architectures' in the Manifest, so a wrong entry for the
  other architecture shows only in the publish workflow's pkgcheck.
