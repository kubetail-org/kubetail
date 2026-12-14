---
title: An install a package manager owns makes no update check
date: 2026-12-11
scope: repo
status: Accepted
---

# An install a package manager owns makes no update check

## Context

Kubetail Desktop reaches Linux users two ways: the release's own `.deb` and `.rpm`, installed by
hand, and a channel that a package manager follows and updates: the PPA, COPR, OBS, the AUR and
GURU, each built from the vendored source archive or from the `.deb`. On macOS, MacPorts builds
the app without the `updater` cargo feature, so it makes no check
([macOS gets the app on MacPorts](2026-12-04-macos-gets-the-app-on-macports-built-from-the-vendored-source.md)).
WinGet and Chocolatey install the release's own `.msi`, and their ADRs keep the in-app updater on
([WinGet](2026-12-04-windows-gets-the-app-on-winget-and-the-msi-keeps-one-upgrade-code.md),
[Chocolatey](2026-12-04-windows-gets-the-app-on-chocolatey-which-installs-the-release-msi.md)).

The host now checks for updates on Linux too
([the host checks for updates on every platform](2026-12-11-the-host-checks-for-updates-on-every-platform-and-the-webview-shows-its-offer.md)).
On an install its channel updates, a notice would tell the user what `apt`, `dnf`, `zypper`,
`pacman` or `emerge` tells them, sometimes before the channel has the release, and would send a
request the user did not need. The PPA, COPR and OBS packages and the AUR's source package build
the same sources with the same default features as the release, so a build-time switch would have
to be added to each.

## Decision

**An install a package manager owns makes no check and shows nothing.** Its channel tells the
user.

**Each Linux channel's package installs a marker, `/usr/lib/kubetail-desktop/install-channel`**: a
one-line, newline-terminated, mode-0644 text file holding the channel's id, a service and what
it serves there: `ppa:kubetail/kubetail`, `copr:kubetail/kubetail`, `obs:home:kubetail`,
`aur:<package>` or `guru:dev-util/<package>`. The host tests only that it exists (`updater::package_manager_owns`), before any
request (`updater::watch_direct_install`). It looks under the prefix its own program is installed
in, `<prefix>/lib/kubetail-desktop/install-channel` for `<prefix>/bin/kubetail-desktop`
(`updater::package_manager_marker`), as the Local Server finds bwrap and pasta, so a package under
another prefix installs the marker there. The release's own `.deb` and `.rpm` carry none: **no
marker means a direct install.** A lookup that fails, of the program's path or of the marker,
has not shown the marker absent, so the app makes no check and logs why. Each package writes the
file in its format's own way, and the build checks fail on a channel package without it and on a release package with it.

**WinGet and Chocolatey installs are direct installs**: they install the release's `.msi`, carry
no marker, and keep the in-app updater. **MacPorts keeps building without the `updater` feature.**

## Alternatives considered

- **Check everywhere, and on a channel's install say "update through your package manager".** It
  makes a request the user's channel makes for them, and tells them nothing their package manager
  will not. The notice would also be wrong for a day or more after each release, until the channel
  builds it.
- **A build-time stamp**: each channel builds with a cargo feature or an environment variable
  that turns the check off. The `-bin` packages of the AUR and GURU repackage the release's
  `.deb`, so they cannot rebuild it; the stamp would hold for some channels and not others. A file
  is something every package format can install.
- **The Local Server checks**, and the marker is the Local Server's to read. The host is the one checker
  (see the ADR above), so the host reads the marker.
- **An inverse marker: the release's own packages install a "direct install" file**, and its
  absence stops the check. The `-bin` packages that repackage the `.deb` would inherit it and have
  to delete it. A channel that forgot would check and offer what its package manager already
  will; with the marker on the channel's side, a channel that forgets shows a notice someone
  reports, and a direct install never goes silent.
- **Name the file `channel`.** The update manifest's `channel` is the release track, `stable`,
  and the same module reads both. An install channel is a route a package reaches the user by.
- **Name the service alone** (`ppa`, `aur`). Anyone's PPA would write the same word, and the AUR
  and GURU each carry two packages, so a message could name neither the repository nor the
  package to upgrade.
- **A versioned JSON file.** A package installs the file with the program that reads it, so the
  two never differ in version, and every package format writes a line with `printf`.
- **Put the file in `/usr/share/kubetail-desktop/` or `/etc/`.** The app has no directory under
  `/usr/share/`, and a file in `/etc/` is a conffile the user's copy can drift from. Python's
  `EXTERNALLY-MANAGED` and electron-builder's `package-type` sit in the program's own directory
  too.
- **Read the package database** (`dpkg -S`, `rpm -qf`, `pacman -Qo`) to learn who installed the
  binary. Each distro answers differently, a hand-installed `.deb` is in the same database as the
  PPA's, and it runs a program at launch.

## Consequences

- A channel that builds or repackages the app must install the marker, or its users get a notice
  they cannot act on in the app. `check-builds-desktop.yml` and `check-guru-package.sh` fail on a
  channel package without it, and `apps/desktop/scripts/check-linux-package.sh` on a release
  package with it (`the_release_packages_carry_no_package_manager_marker` pins the release side).
- A channel package's file list is the release's plus the marker; the build checks that compare
  them allow exactly that difference.
- Anyone can create the marker by hand to silence the check, which is a choice they may make.
- The marker's content is not read, so a future reader may use it (to name the channel, or the
  command that upgrades it, in a message) without changing a package. Its first line is the id;
  a later format may add lines after it.

## Revisit when

A Linux channel ships the release's own package unchanged (a Flatpak or Snap repackaging), or the
app gains a switch that turns the check off.
