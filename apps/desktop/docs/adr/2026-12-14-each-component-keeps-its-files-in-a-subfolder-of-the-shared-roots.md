---
title: Each component keeps its files in a subfolder of the shared roots
date: 2026-12-14
scope: cross-cutting
status: Accepted
amends:
  - [The Local Server places Kubetail's folders itself](2026-11-23-the-local-server-places-kubetails-folders-itself.md)
  - [Each folder kind has its own folder on every platform](2026-11-22-each-folder-kind-has-its-own-folder-on-every-platform.md)
amended_by:
  - [Name the Local Server's binary kubetail-local-server](2026-12-15-name-the-local-server-binary-kubetail-local-server.md)
---

# Each component keeps its files in a subfolder of the shared roots

## Context

Kubetail places six roots per OS user: `<config>`, `<data>`, `<state>`, `<cache>`, `<logs>` and
`<runtime>` (`local-server/internal/app/layout`, mirrored by `src-tauri/src/paths.rs`). The sidecar
wrote straight into `<data>` and `<cache>`, and the host straight into `<config>` and `<state>`.
That held while the desktop was the only program using them. The CLI will move off `~/.kubetail`
onto the same roots, and the sidecar is to become a Local Server that more than one client may
start. Files kept at the top of a root would then collide, and no component could tell its own
files from another's.

Two roots did not fit either. The macOS `<config>` was `~/Library/Application Support/Kubetail/config`,
where no one types a path, and it is to hold files a person edits. The Windows `<runtime>` was
`…\Kubetail\run`, the one folder there not named for its root.

The fence kept a sandboxed command and the file tools out of the build's own roots only. A dev
build could write a release's config, which steers every Kubetail program.

## Decision

**A component writes only under its own subfolder of `<config>`, `<data>`, `<state>` and
`<cache>`.** The sidecar, named in prose the Local Server and in a file, folder, socket or binary
name `server`, keeps `<data>/server/` and `<cache>/server/` (`pathsOf` in
`local-server/internal/app/paths.go`). The desktop host keeps `<config>/desktop/` (its settings,
`settings.json`) and `<state>/desktop/` (the window state, the OS notifications' cursor and the
webview profile on Linux and Windows). File names inside a subfolder keep their names. The CLI's
places, `<state>/cli/` and `<cache>/cli/`, are reserved and hold nothing until it moves.

**`<logs>` and `<runtime>` stay flat; their file names carry the component**: `server.log`,
`desktop.log`, `desktop-webview.log`, and the socket `server-<host pid>-<n>.sock` (on Windows the
pipe `\\.\pipe\kubetail-local-server-<host pid>-<n>`). A subfolder in `<runtime>` would lengthen every
sandboxed run's socket path, which must fit `sun_path`. The Windows `<runtime>` is
`…\Kubetail\runtime`.

**The server's lock is `<data>/server/server.lock`.** `XDG_RUNTIME_DIR` can be set in a desktop
session and unset over SSH, so two launchers could compute two runtime roots for one data folder;
the lock beside the database is what keeps a second writer out. `<data>/server` is made and
refused when it is a link before the lock is taken in it (`lockDataDirectory`).

**Config has two layers.** Each component's machine-owned files are in its subfolder of
`<config>`, which only it writes. The top of `<config>` is reserved for files a person edits and no
program writes, which will override the machine-owned ones; their names and schema are not
decided. `make uninstall-desktop` and `make clean-desktop-data` delete `<config>` whole, a
person's files with it: each is a reset. The uninstall deletes a release's config wherever a
release keeps it; the dev cleanup deletes the dev build's own folders alone.

**The macOS `<config>` is `~/.config/kubetail`** (`kubetail-<profile>` for a dev build), fixed
there without reading `XDG_CONFIG_HOME`: a desktop started from the Dock and a CLI started in a
terminal can see that variable differently.

**Every build fences a release's config folders**: `~/.config/kubetail` on Linux and macOS, and a
release's `<config>` where that is another folder (`%APPDATA%\Kubetail\config` on Windows, on
Linux `$XDG_CONFIG_HOME/kubetail` when it is set), whatever the build's profile
(`Layout.HomeConfig` and `ReleaseConfig`, in `layouts.json`). `Layout.Dirs()` hands them to the
file tools and the sandbox, and the Local Server's start treats them as it treats the build's own
folders: one that is missing is made, empty and 0700, and a link to nothing there fails the
start. A folder that is there is compared as a file, so no other spelling reaches it,
and bwrap, which hides only a folder that is there, has one to hide. The CLI's `~/.kubetail` is
not fenced. The
fence stays on the roots, not on `server/`, so the other components' places are shut too.

**The binary is `kubetail-server`.** On macOS its name is the signing identifier every keychain
item trusts (`check-macos-app.sh`). The code keeps its names: the `apps/desktop/sidecar` folder,
its Go module and packages, its flags and the host's `services/sidecar`.

**Nothing migrates.** A build neither reads nor removes what an earlier one left at the old paths,
and a macOS keychain item an earlier build stored trusts `kubetail-sidecar`, so it reads as no
credential. The moves ship in one release, so a user starts over once.

## Alternatives considered

- **The lock in `<runtime>`.** It is the session's folder, but launchers can disagree on where it
  is; the data folder is the one place every launcher agrees on.
- **A subfolder per component in `<runtime>` and `<logs>`.** The runtime one costs socket path
  length a sandboxed run cannot spare; a log folder per component would split what a person opens
  to read one incident.
- **Fence only the build's own roots.** A dev build's assistant could then write a release's
  config.
- **Migrate the old paths.** Every format, the keychain items included, would need a mover and a
  test for it, kept for as long as an old build may be upgraded. The users are few and the app is
  pre-1.0, so the loss is accepted instead.

## Consequences

- No file is written straight into `<config>`, `<data>`, `<state>` or `<cache>`; a new path goes
  in its owner's subfolder.
- `layouts.json` holds the host and the Local Server to one answer for the new places too.
- The cleanup scripts delete each top folder whole, every component's subfolder with it.
- Upgrading users lose their chats, caches, settings and, on macOS, their stored credentials, by
  decision.

## Revisit when

The CLI moves onto the roots, or the server is shared by many clients and writes its endpoint
beside its lock.
