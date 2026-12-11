---
title: The COPR package builds for rawhide, EPEL 10 and Mageia
date: 2026-12-11
scope: repo
status: Accepted
amended_by:
  - [CI builds the COPR package on each chroot it publishes for](2026-12-11-ci-builds-the-copr-package-on-each-chroot-it-publishes-for.md)
amends:
  - [Fedora gets the app on COPR, built from the vendored source](2026-12-04-fedora-gets-the-app-on-copr-built-from-the-vendored-source.md)
---

# The COPR package builds for rawhide, EPEL 10 and Mageia

## Context

`kubetail-desktop` built for the `kubetail` COPR project's Fedora release chroots alone, with no
rawhide, EPEL, Mageia or RHEL chroot. The project builds the CLI for many more. Issue #2276.

A build of 0.1.0 for every chroot of the project, on 2026-12-11, sorted them:

- `fedora-rawhide` and `epel-10` (CentOS Stream 10 with EPEL) built.
- `rhel+epel-10` failed only on Rust: RHEL 10 carries 1.97, and the spec requires the pinned 1.99.1.
  It built once the chroot took Rust from the `kubetail/rust` COPR project.
- `mageia-10` failed on Rust, which is 1.95 there, and on the tray library's `-devel` package,
  which Mageia names `lib64ayatana-appindicator3-devel`.
- `mageia-cauldron`, Mageia's development branch, failed twice the same day for reasons not ours:
  once on mirrors that no longer carried the packages its metadata named, then on its
  `golang-1.27.4-1.mga11`, built from Go 1.27.3's source.
- RHEL, CentOS Stream and EPEL 8 and 9 carry no WebKitGTK 4.1, as
  [the Linux packages do not support RHEL 9](2026-12-04-the-linux-packages-do-not-support-rhel-9.md)
  found. `rhel-10` and `centos-stream-10` without EPEL carry neither WebKitGTK 4.1 nor the tray
  library. Amazon Linux and Azure Linux carry neither, and run no desktop.
- Mageia 9's repositories are archived.

## Decision

**The package builds for the project's `fedora-<N>`, `fedora-rawhide`, `epel-10`, `rhel+epel-10`
and `mageia-10` chroots, on `x86_64` and `aarch64`.** `publish-desktop-copr.yml` reads them from
the project, as it reads the Fedora releases.

**The spec requires the tray library as `pkgconfig(ayatana-appindicator3-0.1)`**, which every one
of them provides, as the OBS spec does.

**The `rhel+epel-10` and `mageia-10` chroots take Rust from the `kubetail/rust` COPR project**,
which builds the pinned Rust for them. Users get it through the `kubetail` repository; they never
enable `kubetail/rust`. The other chroots build with their own Rust. `mageia-10` also takes Go
from `kubetail/golang`, as the CLI does there.

## Alternatives considered

- **Fedora releases alone.** RHEL 10, CentOS Stream 10 and Mageia users would install the `.rpm`
  by hand, which never updates, though their chroots build the app with a spec change and a Rust
  build.
- **No development branches.** Rawhide builds with no extra work, and shows a break in the next
  Fedora before it ships.
- **Mageia cauldron.** It would warn of a break before Mageia 11, but its users are few, Mageia
  10 covers Mageia's, and its two failures in a day were Mageia's to fix. Mageia 11's own chroot
  can be added when it ships.
- **`rhel-10` and `centos-stream-10` without EPEL.** WebKitGTK 4.1 and the tray library come from
  EPEL alone; `rhel+epel-10` and `epel-10` cover the same users.
- **Mageia 9.** It would need a second Rust build in `kubetail/rust`, for a release its project
  has archived, on `x86_64` alone.
- **Lower the spec's Rust floor to what RHEL 10 and Mageia 10 carry.** The app is built and tested
  with the pinned Rust alone, and a crate update can raise its minimum Rust at any time.

## Consequences

- RHEL 10, CentOS Stream 10 and Mageia users install with `dnf copr enable kubetail/kubetail`
  and update with `dnf upgrade`. RHEL and CentOS users enable EPEL first.
- A Rust pin newer than a chroot's Rust fails that chroot's build until `kubetail/rust` builds the
  pin for it. Today that is `rhel+epel-10` and `mageia-10`.
- `kubetail/rust`, and the chroots that take Rust from it, are set in COPR, not in this repo.
- `check-builds-desktop.yml` builds the spec on `fedora:latest` alone. A break on EPEL or Mageia
  shows first in COPR, after a release.
- Rawhide changes under the package; its builds fail for reasons not ours, and a failed chroot
  leaves the others' builds standing.

## Revisit when

RHEL 10 or Mageia 10 carries the pinned Rust, a chroot fails every release for a reason not ours,
or Mageia 11 ships.
