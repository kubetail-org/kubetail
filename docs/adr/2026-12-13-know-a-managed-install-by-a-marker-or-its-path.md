---
title: Know a managed install by a marker or its path
date: 2026-12-13
scope: cli
status: Accepted
---

# Know a managed install by a marker or its path

## Context

The CLI's update notice (#2310) is for installs no package manager owns: on an install a channel updates, it would tell the user what their package manager tells them, and make a request they do not need. The CLI reaches users through many channels. The PPA, COPR, OBS, the AUR, GURU, Alpine and MacPorts build from the vendored source; the AUR's `kubetail-bin` installs the release's own binary to `/usr/bin`; the Docker image copies it to `/usr/local/bin`; Homebrew, Nix, Snap, krew, asdf, WinGet, Chocolatey and Scoop each put it under a directory of their own. `scripts/install.sh` and a binary downloaded by hand are direct installs.

The desktop app settled the same question for its Linux packages with a marker file ([ADR](../../apps/desktop/docs/adr/2026-12-11-an-install-a-package-manager-owns-makes-no-update-check.md)).

## Decision

`updatecheck.InstallChannel()` resolves the program's own path through its symlinks, then names the channel that owns it:

1. **A marker**: `<prefix>/lib/kubetail/install-channel` for a program in `<prefix>/bin/`, one newline-terminated line holding the channel's id, mode 0644. A program in any other directory has no marker, so a copy beside a package's prefix does not take on its channel. The package of every channel that builds or repackages the CLI installs it: `ppa:kubetail/kubetail`, `copr:kubetail/kubetail`, `obs:home:kubetail`, `aur:<package>`, `guru:<category>/<package>`, `alpine:kubetail`, `macports:kubetail` and `docker`.
2. **A path rule**: the program sits under a directory a package manager owns. Homebrew by a `Cellar` directory in its path, Nix under `/nix/store/`, Snap under `/snap/`, krew under `$KREW_ROOT`, asdf under `$ASDF_DATA_DIR`, WinGet under a `WinGet\Packages` directory, Chocolatey under `%ChocolateyInstall%` and Scoop under `%SCOOP%` or `%SCOOP_GLOBAL%`, each at its documented default when its variable is unset.
3. **Otherwise `direct`.**

A lookup that fails, of the program's path or of a marker, has not shown the install direct: it is an error, and no check runs. An empty marker is a managed install of an unnamed channel, `unknown`, so `touch` creates a marker by hand.

The prefix may be a directory others can write, such as `/tmp` for a program in `/tmp/bin/`, and the id is printed to a terminal. So the CLI opens the marker without following a symlink or waiting on a FIFO, and checks the file it opened: a regular file of at most 256 bytes, whose id holds only `A-Z`, `a-z`, `0-9` and `:/._@+-` and is not `direct`, which a marker would deny. Any other is an error. These checks bound what a marker in such a prefix can do to the CLI; they do not show who wrote it, since anyone who can write the prefix can write a valid marker. `kubetail version` prints the version and the channel, one per line; `kubetail --version` is unchanged.

The marker is the desktop's design in a file of the CLI's own, `lib/kubetail/` beside the desktop's `lib/kubetail-desktop/`: the two are separate packages, installed and removed apart and often from different channels.

## Alternatives considered

- **A link-time stamp**, a `-X` variable each channel sets. The AUR's `kubetail-bin` and the Docker image use the release's own binary, which no channel rebuilds, so the stamp would hold for some channels and not others. A file is something every package format can install, and it covers every channel that builds from source.
- **Markers alone.** Homebrew, krew, WinGet, Chocolatey and Scoop install the release's own archive, and the Nix and Snap packages are read-only once built: none has a step that writes a file beside the program, and each already puts it under a directory only it uses.
- **Path rules alone.** A Linux distro's package installs to `/usr/bin`, where `scripts/install.sh` may also put the program.
- **Share the desktop's marker.** The app and the CLI come from different channels: a marker the app's package installed would silence the CLI installed by hand, and removing either package would remove the other's.
- **Read the package database** (`dpkg -S`, `rpm -qf`, `pacman -Qo`). Each distro answers differently, a hand-installed package is in the same database as a channel's, and it runs a program on every command.

## Consequences

- A new channel adds a marker to its package or a path rule, or its users see a notice they should not.
- Anyone can create the marker by hand to silence the check.
- A path rule trusts the manager's layout: a manager that moves its directory, or a user who installs the binary there by hand, changes the answer. The build checks hold each channel to it before a release, and the channel checks after.

## Revisit when

The CLI installs its own updates, or a channel that neither installs a file nor owns a directory appears.
