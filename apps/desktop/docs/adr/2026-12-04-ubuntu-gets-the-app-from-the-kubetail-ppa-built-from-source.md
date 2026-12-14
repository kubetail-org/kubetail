---
title: Ubuntu gets the app from the Kubetail PPA, built from source
date: 2026-12-04
scope: repo
status: Accepted
amended_by:
  - [The Launchpad builds take Go 1.27 from longsleep's PPA](2026-12-04-the-launchpad-builds-take-go-1-27-from-longsleeps-ppa.md)
  - [The PPA publishes for Ubuntu 26.10 and drops 25.10](2026-12-05-the-ppa-publishes-for-ubuntu-26-10-and-drops-25-10.md)
amends:
  - [Linux ships only the .deb and the .rpm](2026-11-07-linux-ships-only-the-deb-and-the-rpm.md)
  - [Desktop pre-releases are rc.N, mapped to a version per package format](2026-11-06-desktop-pre-releases-are-rc-n-mapped-per-package-format.md)
---

# Ubuntu gets the app from the Kubetail PPA, built from source

## Context

Linux gets no in-app updates. An Ubuntu user who installs the release's `.deb` by hand never gets
an update. The CLI is in `ppa:kubetail/kubetail` as `kubetail-cli`, which `publish-cli-launchpad.yml`
uploads from `.github/ci-config/launchpad/`, for `jammy noble questing resolute`. Issue #1967.

Launchpad builds a PPA's packages from a signed source upload, on its own builders, with no network.
Each desktop release ships `kubetail-desktop-<version>-vendored.tar.gz`, which builds offline with
Go and Rust at least as new as the repo pins
([publish a vendored source archive for the build farms](2026-12-04-publish-a-vendored-source-archive-for-the-build-farms.md)).
A build takes its toolchains from the series' archive and from the PPAs the PPA depends on.
`ppa:kubetail/kubetail` depends on `ppa:longsleep/golang-backports`, which carries newer
`golang-1.26` builds than the archives; the CLI's Go comes from there.

When this was written, the repo pinned Rust 1.99.1, and the newest Rust in each series' archive
was:

| Series   | Rust         |
| -------- | ------------ |
| jammy    | `rustc-1.91` |
| noble    | `rustc-1.97` |
| questing | `rustc-1.91` |
| resolute | `rustc-1.97` |

`local-server/go.mod`'s `go` line is the pinned patch, which an archive's and longsleep's Go reach some
days after a bump. Debian's Go never downloads a newer toolchain.

The `.deb` carries AppArmor profiles for bwrap and pasta, which its `postinst.sh` loads. Ubuntu
23.10 and later need them, since they restrict unprivileged user namespaces.

## Decision

The PPA carries a `kubetail-desktop` source package for **noble and resolute**, built on amd64 and
arm64. jammy and questing are left out: their archives carry no Rust that builds the host.

- **It builds from the release's vendored archive**, uploaded unchanged as the orig tarball, by
  `VENDORED.md`'s commands, with `rustc-1.97` and `cargo-1.97` from the archive and `golang-1.26-go`
  at least as new as the archive's `go` line. Launchpad holds a build whose Go is not there yet in
  dependency wait, and retries it when it lands.
- **It installs the `.deb`'s files at the `.deb`'s paths**, the AppArmor profiles included, and
  takes `src-tauri/linux/postinst.sh` and `prerm.sh` as its maintainer scripts, so the profiles load
  as the `.deb`'s do. debhelper adds `copyright` and `changelog.Debian.gz` in
  `/usr/share/doc/kubetail-desktop/`.
- **The PPA takes finals alone.** A source package's version is `<x>.<y>.<z>-<revision>~<series>1`,
  which sorts after the release's `.deb` of the same version, so a hand-installed `.deb` upgrades to
  the PPA's. `publish-desktop-launchpad.yml` uploads one on a `desktop/v<x>.<y>.<z>` release and
  rejects any other version. `build-launchpad-source.sh` maps a SemVer pre-release's `-` to `~` for
  the commits CI builds.

The packaging is `.github/ci-config/launchpad-desktop/`. `apps/desktop/scripts/build-launchpad-source.sh`
renders it into the unpacked archive for one series, for the publish workflow and for the check.

`packages-desktop.yml` runs `scripts/build-launchpad-package.sh` on amd64 and arm64: in an
`ubuntu:24.04` container it installs the build dependencies from the archive and longsleep's PPA,
then builds the binary package with `--network none`. It fails when the package's files or their
modes differ from the CI-built `.deb`'s, apart from debhelper's two, then installs it with
`check-linux-package.sh`, which fails on a library `ldd` cannot find.

## Alternatives considered

- **Map `<x>.<y>.<z>-rc.<n>` to `<x>.<y>.<z>~rc<n>` and upload rcs.** dpkg sorts it before the
  final, but a PPA package has one version per series, so an rc would reach every user's
  `apt upgrade`.
- **Repackage the release's `.deb` in a source package.** Launchpad builds binaries from source,
  and the CLI's package does too; a source package that only unpacks a prebuilt binary skips that.
- **Ship a Rust toolchain in the source package** as a second orig tarball, so jammy and questing
  build too. It adds a prebuilt compiler for each architecture to every upload.
- **Depend on another PPA for Rust.** It would put a third party in the build of every release.
- **Build-Depend on `rustc` and `cargo`**, the series' default. They are 1.75 on noble.
- **Test the build on `ubuntu:22.04`,** as the vendored check does. jammy has no Rust that builds the
  host, so noble, the oldest series the PPA builds for, is the one tested.

## Consequences

- noble and resolute users install the app with `apt` and update with `apt upgrade`.
- The package builds with Rust 1.97 while the repo pins a newer one. `packages-desktop.yml` builds
  it so on each push to `main`, so a change that needs a newer Rust fails there, and
  `release-desktop.yml` refuses its tag. Moving to a newer `rustc-1.<n>` changes `control.tmpl`,
  `rules` and the check's container together, and needs the archive of each series to carry it.
- A Go bump leaves the PPA's builds waiting until longsleep's PPA carries that Go.
- jammy and questing users get no package: the release's `.deb` is theirs, with no updates.
- resolute's build is not tested: it uses the same Rust as noble on a newer system.
- The `.deb`'s file layout is the package's: a change to `tauri.linux.conf.json`'s `deb` files fails
  `packages-desktop.yml` until `rules` installs the same. The desktop entry is a third copy,
  `kubetail-desktop.desktop` beside `rules`.
- Each release adds a 100 MB orig tarball to the PPA, against its 8 GiB limit, until Launchpad
  removes the superseded versions.
- A farm build is not the binary CI tested: another toolchain and another base system. The offline
  build and install check are what test it before a release.

## Revisit when

An archive of jammy or questing carries a Rust that builds the host, the host needs a Rust newer
than noble's, or the desktop needs testers in the PPA before a final.
