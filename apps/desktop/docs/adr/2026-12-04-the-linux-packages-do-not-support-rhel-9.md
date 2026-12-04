---
title: The Linux packages do not support RHEL 9
date: 2026-12-04
scope: repo
status: Accepted
---

# The Linux packages do not support RHEL 9

## Context

`packages-desktop.yml` installs the `.rpm` on Rocky 9 as a stand-in for RHEL 9 and its rebuilds ([build and install the desktop's Linux packages on every push to main](../../../../docs/adr/2026-12-04-build-and-install-the-desktops-linux-packages-on-every-push-to-main.md)). Its first run, on 2026-12-04, failed there on both architectures: Rocky 9's BaseOS, AppStream and Extras provide neither `libwebkit2gtk-4.1.so.0` nor `libayatana-appindicator3.so.1`, which the app links. The bundle jobs also build on glibc 2.35, and RHEL 9 ships 2.34. Issue #1958.

`release-desktop.yml` refuses a tag unless that workflow passed on the tagged commit, so a leg that always fails blocks every release.

## Decision

The Linux packages do not support RHEL 9 or its rebuilds (Rocky, Alma). `packages-desktop.yml` does not install on them.

## Alternatives considered

- **Install EPEL in the Rocky leg and support "RHEL 9 with EPEL".** EPEL may provide the AppIndicator library, but WebKitGTK 4.1 and the glibc floor would remain, and a user would need a third-party repository first.
- **Keep the leg with `continue-on-error`.** It would report a failure nobody acts on, and a leg that never passes stops anyone reading it.
- **Build the packages on an older base.** It lowers the glibc floor alone; the missing libraries stay missing.

## Consequences

RHEL 9, Rocky 9 and Alma 9 users have no supported package. The `.rpm` is tested on Fedora and openSUSE alone.

## Revisit when

A RHEL release ships WebKitGTK 4.1 and a glibc at or above the bundle jobs', or users of RHEL 9 ask for the app.
