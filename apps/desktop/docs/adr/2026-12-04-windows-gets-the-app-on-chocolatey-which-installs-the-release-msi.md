---
title: Windows gets the app on Chocolatey, which installs the release's MSI
date: 2026-12-04
scope: repo
status: Accepted
amends:
  - [The updater trusts a current and a standby key](2026-11-08-the-updater-trusts-a-current-and-a-standby-key.md)
---

# Windows gets the app on Chocolatey, which installs the release's MSI

## Context

The CLI is on Chocolatey (`choco install kubetail`, `publish-cli-chocolatey.yml`); the desktop app
is not. Each desktop release attaches a signed MSI for amd64 and arm64,
`kubetail-desktop-<version>-windows-<arch>.msi`, and `SHA256SUMS`. Issue #2007.

The MSI updates itself: the host checks the update manifests and, on the user's click, runs
`msiexec` on the next release's MSI
([the updater trusts a current and a standby key](2026-11-08-the-updater-trusts-a-current-and-a-standby-key.md)).
That is a major upgrade, with a new product code. Chocolatey records the version of the package it
installed and knows nothing of an install it did not run. Its community repository moderates each
version, so a package can appear days after its release, and after a later release's.

## Decision

**A `kubetail-desktop` package that installs the release's MSI**, rendered from
`.github/ci-config/chocolatey-desktop/` by `apps/desktop/scripts/render-chocolatey-package.sh`.
Its install script downloads the MSI for the machine's architecture and checks it against the
release's `SHA256SUMS`.

**The app keeps its updater, and the package says so.** The package and the updater cannot agree
on the installed version: Chocolatey's record stays at the package's version after an update in
the app. Two rules keep the disagreement harmless:

- **The install never downgrades.** It reads the installed MSI's version and leaves an app newer
  than the package in place, so a late approval or `choco upgrade` does not undo an update.
- **The uninstall finds the app by its name**, `Kubetail`, not by the product code recorded at
  install, which an update in the app replaces.

**Finals alone.** `publish-desktop-chocolatey.yml` runs on a `desktop/v<x>.<y>.<z>` release,
installs the packed package on amd64 and arm64, checks the installed version and that the app
starts its Local Server, uninstalls it, then pushes.

**Checked daily, as built.** `check-builds-desktop.yml` builds main's MSI unsigned, at version
0.0.0, and installs the package from it. It and the publish workflow run
`apps/desktop/scripts/check-chocolatey-package.sh`, which installs from the community repository
when given no source.

## Alternatives considered

- **Turn the updater off for a Chocolatey install**, as the MacPorts port builds without it. The
  package installs the signed MSI, so it cannot choose a build; the app would have to detect its
  installer at run time, from a file or a registry value the package writes, with code and tests
  of its own. An MSI is the app's own installer, and an update in the app installs what the next
  package would.
- **Ship the MSI inside the package.** Chocolatey's moderators then need a `VERIFICATION.txt` and
  a license file, and each package grows by the MSI, for no gain over a checksummed download.

## Consequences

- Windows users install with `choco install kubetail-desktop`. `choco list` may show an older
  version than the app's after an update in the app.
- The daily build check installs an unsigned MSI, so it does not exercise the signature; the check
  before a push is the first install of a signed release's package.
- Nothing checks the published package daily: `check-channels-desktop.yml` gets a Chocolatey job,
  running the same script with no source, once Chocolatey approves the first version.
- A rename of `productName` in `tauri.conf.json` needs the install and uninstall scripts changed.

## Revisit when

Chocolatey records versions installed outside it.
