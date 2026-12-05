---
title: Windows gets the app on WinGet, and the MSI keeps one upgrade code
date: 2026-12-04
scope: repo
status: Accepted
---

# Windows gets the app on WinGet, and the MSI keeps one upgrade code

## Context

On Windows the desktop app is a download from the release page. The CLI is in WinGet
(`Kubetail.Kubetail`, `publish-cli-winget.yml`). Each desktop release attaches
`kubetail-desktop-<version>-windows-amd64.msi` and `-arm64.msi`, signed through SignPath. Issue
#2006.

The app updates itself on Windows: the updater downloads the next MSI and runs `msiexec` on it
([the updater trusts a current and a standby key](2026-11-08-the-updater-trusts-a-current-and-a-standby-key.md)).
Tauri builds each MSI with a new product code and a major upgrade under one upgrade code, so the
next MSI replaces the installed one only when the upgrade codes match. Tauri derives the upgrade
code from the product name unless `bundle.windows.wix.upgradeCode` sets it. WinGet finds an
installed MSI by the product codes and upgrade codes its manifests name, and reads its version from
Apps and Features.

## Decision

**A `Kubetail.KubetailDesktop` package that installs the release's MSIs**, x64 and arm64, rendered
from `.github/ci-config/winget-desktop/` by `apps/desktop/scripts/render-winget-manifest.sh`, with
each MSI's checksum from the release's `SHA256SUMS`.

**`tauri.conf.json` pins the upgrade code** to the one Tauri derived from `Kubetail`, and
`the_msi_keeps_its_upgrade_code` holds it there. The installer manifest names it under
`AppsAndFeaturesEntries`, read from `tauri.conf.json`. An install the updater moved on is then the
same install to WinGet, at the version the MSI wrote: `winget list` shows it, and `winget upgrade`
offers only a newer final.

**The in-app updater stays on.** WinGet and the updater install the same signed MSI, so either may
move an install forward.

**Finals alone.** `publish-desktop-winget.yml` runs on a `desktop/v<x>.<y>.<z>` release and opens a
pull request on `microsoft/winget-pkgs` from `kubetail-org/winget-pkgs`, as the CLI's workflow
does. `check-builds-desktop.yml` validates `main`'s manifests daily.

## Alternatives considered

- **Leave the upgrade code derived.** It holds while the product name does; renaming the product
  would orphan every install, from the updater and from WinGet alike.
- **Name each MSI's product code in the manifest.** It changes with every build, so it matches only
  the version that wrote it, and reading it needs the MSI on the runner.
- **Turn the updater off for a WinGet install**, as the MacPorts port does. A WinGet install is the
  release's MSI, per machine, which the updater replaces as Windows Installer expects; nothing goes
  stale behind WinGet.

## Consequences

- Windows users install with `winget install Kubetail.KubetailDesktop`.
- The upgrade code can never change: a new one would install beside the old app, not over it.
- Nothing installs the manifests before a release: the daily check validates them against stand-in
  checksums, and winget-pkgs' pipeline installs the release's MSIs before its pull request merges.
