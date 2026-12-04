---
title: Build and install the desktop's Linux packages on every push to main
date: 2026-12-04
scope: repo
status: Superseded by [call-the-package-workflows-from-packages-yml-with-a-concurrency-group](2026-12-04-call-the-package-workflows-from-packages-yml-with-a-concurrency-group.md)
amended_by: [The Linux packages do not support RHEL 9](../../apps/desktop/docs/adr/2026-12-04-the-linux-packages-do-not-support-rhel-9.md)
---

# Build and install the desktop's Linux packages on every push to main

## Context

Kubetail Desktop's `.deb` and `.rpm` were built only by `release-desktop.yml`, and every job there checks out `refs/tags/desktop/v<version>`, a dispatch dry run included. A package that failed to install or link was found only after a tag was pushed, and fixing it meant re-tagging or bumping the version. One check installed a package at all: `check-bundle-linux` installs the `.deb` on Ubuntu 24.04 and runs the sandbox's chains. Nothing installed the `.rpm`, or either package on another distro. Two gaps were known: the rpm required `libcap`, a Fedora package name that openSUSE calls `libcap2`, and nothing checked whether a build on `ubuntu-22.04`, with glibc 2.35, runs on RHEL 9's 2.34. Issue #1954.

`package-healthcheck.yml` tested the CLI's published channels nightly. Its name sat one letter from the workflow this decision adds, for a different job.

## Decision

`packages-desktop.yml` builds both packages on every push to `main`, and on a dispatch, the same way the release does: on the release's runners, through `make build-desktop-linux-packages`, under a version derived from the commit. It runs the sandbox's chains on Ubuntu 24.04, and installs each package with its distro's own manager in a container of Debian 12, Ubuntu 22.04, Fedora, openSUSE Leap and Tumbleweed, and Rocky 9, failing on any library `ldd` cannot find (`apps/desktop/scripts/check-linux-package.sh`). A failure on `main` opens an issue.

`release-desktop.yml`'s Plan fails a tag push unless `packages-desktop.yml` succeeded on the tagged commit, so a bad tag fails before any signing or notarization. `check-bundle-linux` stays as the release's last check of the packages it ships.

The workflows that install packages are two families, by what they check: `packages-<component>.yml` checks what `main` would ship, and `channels.yml`, renamed from `package-healthcheck.yml`, checks what already shipped. Neither has a caller workflow.

## Alternatives considered

- **Build the packages on every pull request.** Each run is a full sidecar and Tauri build per architecture. `main` catches a break before any tag, and a dispatch runs the workflow on a branch on demand.
- **Let a dispatch of `release-desktop.yml` build the branch it runs on.** It would test the packages on demand, but nothing would run it before a tag, and its attestation would name a branch.
- **A `ci-desktop-packages.yml` called from `ci.yml`.** `tools/cicallers` requires `ci.yml` to call every `ci-*.yml`, and `ci.yml` runs on pull requests, which this does not.
- **Gate the release on the last run on `main` instead of the tagged commit's.** A later commit's success says nothing about the tagged one.
- **A concurrency group on `packages-desktop.yml`.** GitHub replaces a pending run in a group with a newer one, so a commit whose run was dropped could never pass the gate.

## Consequences

- A package that fails to install or link on a distro of the matrix fails on `main`, before a tag.
- A tag can be cut only on a commit whose run passed; one pushed while that run is in progress fails at Plan, and passes on a rerun of Plan once the run succeeds.
- Each push to `main` spends two Tauri builds, twelve container installs and two VM installs.
- The matrix pins no image by digest: a distro's update can turn `main` red with no change of ours.
- What the matrix finds, such as the RHEL 9 glibc floor, is fixed or documented as a floor in an issue of its own.

## Revisit when

The packages ship for another distro family or format, or a distro's failures become noise the issue it opens no longer earns.
