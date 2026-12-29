---
title: A sandboxed command takes the system's umask, not the shell profile's
date: 2026-12-29
scope: local-server
status: Accepted
---

# A sandboxed command takes the system's umask, not the shell profile's

## Context

Local-Server sets its own umask to `077`, so the files it makes for itself are private
(`local-server/umask_unix.go`). A file the user asks for should not be private by accident.
`app.Config.UserUmask` carries the umask Local-Server was started with, which the Write tool and
every bash command take.

Some users set a stricter umask in their shell profile, such as `umask 077` in `~/.zshrc`. On
macOS, Kubetail is opened from the Dock or Finder and never reads that file, so `UserUmask` is the
system's: `022` unless the user changed it. A command outside the sandbox loads a snapshot of the
profile, and so takes its umask. A sandboxed command and the Sandbox console load no snapshot.

Every other app opened from the Dock follows the system's umask, not the shell's. TextEdit and VS
Code make `0644` files for a user with `umask 077` in `~/.zshrc`.

## Decision

**A sandboxed command, a Sandbox console command and the Write tool take the umask Local-Server
was started with**: the system's, for an app opened from the desktop. **A command outside the
sandbox takes the umask its profile leaves**, since it runs in the user's shell setup
(`dumpBody` in `local-server/internal/tools/bash/snapshot.go`).

Kubetail has no umask setting of its own. A user who wants every app to make private files sets
the system's umask: `sudo launchctl config user umask 077` and a restart on macOS, or the desktop
session's umask on Linux. Kubetail takes it with the rest.

## Alternatives considered

- **Read the profile's umask in the login shell Local-Server runs at each start**
  (`internal/app/userenv`), and set `UserUmask` from it. Every tool would then match the
  terminal. It loses because a sandboxed command loads nothing else from the profile, neither its
  `PATH` nor its aliases, and taking its umask alone breaks that rule. It also adds a value to a
  read that is a security boundary.
- **A Kubetail setting for the umask.** A third place to set what the system and the shell already
  set, for few users.

## Consequences

The rule is the one every desktop app follows: outside the sandbox a command runs in the user's
shell setup; everything else follows the system.

A user with `umask 077` in `~/.zshrc` alone gets `0644` files from a sandboxed command, where their
terminal makes `0600`. The files land in the chat's workspace, which sits in Kubetail's
owner-only folders, or in a folder the user granted.

## Revisit when

A sandboxed command starts to load the user's profile, or users ask for the profile's umask in
the sandbox.
