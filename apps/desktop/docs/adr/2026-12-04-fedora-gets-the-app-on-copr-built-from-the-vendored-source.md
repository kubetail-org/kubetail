---
title: Fedora gets the app on COPR, built from the vendored source
date: 2026-12-04
scope: repo
status: Accepted
amended_by:
  - [The COPR package builds for rawhide, EPEL 10 and Mageia](2026-12-11-the-copr-package-builds-for-rawhide-epel-10-and-mageia.md)
  - [CI builds the COPR package on each chroot it publishes for](2026-12-11-ci-builds-the-copr-package-on-each-chroot-it-publishes-for.md)
amends:
  - [Linux ships only the .deb and the .rpm](2026-11-07-linux-ships-only-the-deb-and-the-rpm.md)
  - [Desktop pre-releases are rc.N, mapped to a version per package format](2026-11-06-desktop-pre-releases-are-rc-n-mapped-per-package-format.md)
---

# Fedora gets the app on COPR, built from the vendored source

## Context

A desktop release ships an `.rpm` for each Linux architecture
([Linux ships only the .deb and the .rpm](2026-11-07-linux-ships-only-the-deb-and-the-rpm.md)).
Linux gets no in-app updates, so a Fedora user who installs it by hand never gets an update. The
CLI is published to the `kubetail` COPR project by `publish-cli-copr.yml`, from a spec that builds
the CLI's vendored source archive. Issue #1968.

COPR builds from a spec and its sources, on Fedora's own toolchains. Each desktop release ships
`kubetail-desktop-<version>-vendored.tar.gz`, which builds the Linux app with no network
([publish a vendored source archive for the build farms](2026-12-04-publish-a-vendored-source-archive-for-the-build-farms.md)).

The `kubetail` project has one repository per chroot, and also builds the CLI for EPEL, Mageia and
RHEL. RHEL 9 and its rebuilds are unsupported by the app
([the Linux packages do not support RHEL 9](2026-12-04-the-linux-packages-do-not-support-rhel-9.md)).

## Decision

**A `kubetail-desktop` package in the `kubetail` project**, built from the vendored source archive
by `.github/ci-config/copr/kubetail-desktop.spec.tmpl`, which `apps/desktop/scripts/render-copr-spec.sh`
renders. Its `%build` runs `VENDORED.md`'s commands; its `%install` puts each file where the
release's `.rpm` has it. It requires its libraries by the sonames rpmbuild derives, and names the
tray's `libayatana-appindicator3.so.1`, which the app loads at run time, as the release's `.rpm`
does. Its `BuildRequires` require the Go and Rust that `local-server/go.mod` and
`src-tauri/rust-toolchain.toml` pin, read by the render script.

**It builds for the project's Fedora release chroots on `x86_64` and `aarch64`**, read from the
project when it publishes, so a Fedora release added to the project for the CLI gets the app too.
No rawhide, EPEL, Mageia or RHEL chroot.

**Finals alone.** `publish-desktop-copr.yml` publishes on a `desktop/v<x>.<y>.<z>` release and
rejects any other version. It renders the spec from the release's tag, so the spec matches the
archive it builds. The render script maps a prerelease to Release `0.<pre>`, as the `.rpm` maps an
rc, only for the versions CI builds.

`packages-desktop.yml` builds the package from each commit's vendored archive with
`apps/desktop/scripts/build-copr-package.sh`: in a `fedora:latest` container, which installs the
spec's `BuildRequires`, then runs `rpmbuild -bb` with `--network none`. It fails when the package's
file list differs from the CI `.rpm`'s, then installs it with `check-linux-package.sh`, on amd64 and
arm64.

The spec is COPR's alone; the OBS package keeps its own, as the CLI's do.

## Alternatives considered

- **Repackage the release's `.rpm` in a spec.** It would ship the binary CI tested, but a COPR
  package is expected to build from source, and the `.rpm` itself already installs on Fedora.
- **Publish rcs too, mapped to Release `0.rc.<n>`.** The project's one repository per chroot would
  carry an rc to every user, as the AUR would.
- **One spec for COPR and OBS, through `%if 0%{?suse_version}`.** It keeps the build and install
  steps in one place, but openSUSE names its `-devel` packages differently and the two publish
  workflows render different templates. The file-list checks keep each spec in step with the
  `.rpm`.
- **List the Fedora chroots in the workflow.** Each Fedora release would need an edit here as well
  as in the project.

## Consequences

- Fedora users install with `dnf copr enable kubetail/kubetail` and `dnf install kubetail-desktop`,
  and update with `dnf upgrade`.
- A COPR build is a different binary from the one CI tested: Fedora's toolchains and libraries.
  `packages-desktop.yml`'s build on `fedora:latest` is what tests it before a release; older Fedora
  releases in the project go untested.
- The `.rpm`'s file layout is the spec's: a change to `tauri.linux.conf.json`'s `rpm` files fails
  `packages-desktop.yml` until the spec installs the same.
- The desktop entry is written twice, by Tauri and in the spec. The file-list check catches a
  missing entry, not a changed line.
- A Fedora release whose Go or Rust is older than the pins cannot build the app until Fedora updates
  them; COPR fails that chroot's build.
- `fedora:latest` moves, and the `copr` job gates `release-desktop.yml`: a break that is not ours
  blocks a release until it is fixed or the job is removed.
- Fedora users get no rc.

## Revisit when

Fedora users need an rc before a final, or the project's Fedora chroots fall behind a release's
pins.
