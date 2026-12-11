---
title: CI builds the COPR package on each chroot it publishes for
date: 2026-12-11
scope: repo
status: Accepted
amends:
  - [Fedora gets the app on COPR, built from the vendored source](2026-12-04-fedora-gets-the-app-on-copr-built-from-the-vendored-source.md)
  - [The COPR package builds for rawhide, EPEL 10 and Mageia](2026-12-11-the-copr-package-builds-for-rawhide-epel-10-and-mageia.md)
---

# CI builds the COPR package on each chroot it publishes for

## Context

`publish-desktop-copr.yml` builds `kubetail-desktop` for the `fedora-<N>`, `fedora-rawhide`,
`epel-10`, `rhel+epel-10` and `mageia-10` chroots. `check-builds-desktop.yml`'s `copr` job built
the spec in `fedora:latest` alone, so a break on the other chroots showed first in COPR, after a
release. Issue #2278.

Each chroot builds with its own repositories: `epel-10` and `rhel+epel-10` with CRB and EPEL, and
`mageia-10` with Rust and Go from the `kubetail/rust` and `kubetail/golang` COPR projects.

## Decision

**The `copr` job builds the spec in a container of each chroot's distro, on `amd64` and `arm64`**,
with `apps/desktop/scripts/build-copr-package.sh <image>`:

- `fedora:latest` for `fedora-<N>`, and `fedora:rawhide` for `fedora-rawhide`.
- `quay.io/centos/centos:stream10` with CRB and EPEL for `epel-10`, and as the stand-in for
  `rhel+epel-10`.
- `mageia:10` with `kubetail/rust` and `kubetail/golang` enabled, as its chroot builds.

`apps/desktop/scripts/enable-copr-repos.sh` enables the chroot's build repositories. The build
script runs it, installs the spec's `BuildRequires` from them, then runs `rpmbuild -bb` with
`--network none`. Each leg fails when its package's file list differs from the CI `.rpm`'s, then
installs the package in a fresh container of its image with only the repositories a user enables:
CRB and EPEL on CentOS, as EPEL's instructions say, and none of the build's `kubetail/*` projects.

**Each leg is named by its chroot**, so a `fedora-rawhide` failure reads as Fedora's development
branch, and the `release-desktop` skill reports it apart from a release's.

## Alternatives considered

- **Red Hat's UBI 10 image for `rhel+epel-10`.** UBI carries no GTK or WebKitGTK `-devel` packages.
- **Build with `mock` and COPR's own chroot configs.** It would match COPR exactly, but `mock`
  needs a privileged container on the runner, and the containers already catch what a chroot's
  packages break.
- **Fedora alone, as before.** EPEL and Mageia carry older Rust and Go and name packages
  differently: the breaks that matter most show only on them.

## Consequences

- A break on any chroot the package publishes for shows in the daily check on `main`, before a
  release.
- CentOS Stream 10 carries Rust 1.100, so the stand-in misses a Rust pin that RHEL 10 and
  `kubetail/rust` lack; `rhel+epel-10` still fails first in COPR.
- `kubetail/rust` builds each Rust pin by hand; a pin bump fails the `mageia-10` legs until it
  does.
- Rawhide changes under the package, so its legs fail for reasons not ours; the releaser judges
  them apart.

## Revisit when

RHEL 10 carries the pinned Rust, a UBI image carries the `-devel` packages, or a chroot is added
to or dropped from `publish-desktop-copr.yml`.
