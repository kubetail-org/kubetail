---
title: Let a folder grant open what it names
date: 2026-12-10
scope: local-server
status: Accepted
---

# Let a folder grant open what it names

## Context

[The sandbox's zones are Kubetail's lists](2026-10-02-the-sandboxs-zones-are-kubetails-lists.md)
kept two kinds of folder shut under a grant that held them, so that "a broad grant must not reach
another user's home or the user's documents by accident":

- **Other users' homes.** At each run `sandbox.Never` read the homes' folder (`/home` on Linux,
  `/Users` on macOS) and put every entry but the user's own on the denied-always list.
- **The documents folders.** `~/Documents`, `~/Desktop` and `~/Downloads` were the `Closed`
  list, a Files Deny on every run, so a grant of the home left them shut and only a grant inside
  one opened it.

The listing had faults of its own:

- **It went stale.** A home made after the list was built stayed readable to the file tools
  until the list was built again.
- **It failed silently.** A homes' folder the user cannot list, such as `/home` at mode `0711`,
  gave an empty list, and nothing said so.
- **It blocked sharing on purpose.** A folder such as `/Users/Shared/specs` sat under an entry of
  the list, so no grant could open it.

Both rules guarded against a grant the user made, not against anything Kubetail opens itself. A
sandboxed command reads no file of the user's but the system's folders and the toolchain folders
Kubetail lists. With no grant it reads neither another home nor a
documents folder for being one, only where one of those reads leads there. The sandbox runs as the user, so the system's permissions already keep another user's
private files from the user. Kubetail's users are technical, and choose what they grant.

## Decision

**A folder grant opens what it names, within the system's permissions, less the denied-always
list, Kubetail's directories and Homebrew's `var` (Linuxbrew's on Linux).** Kubetail closes no
folder by name beyond those; a folder inside Homebrew's `var` can be granted.

- **`Never` names no other user's home and lists no folder.** It names the credential paths under
  the user's own home, `/etc`'s secrets and, on Linux, the rootless container sockets. `/root` is
  not on it: the system closes it to every user but root.
  A grant of `/home`, `/Users`, a folder above them (but `/`, which is refused) or a folder inside
  another user's home is judged like any other folder (`foldercheck.Check`).
- **No folder is read for holding a shell.** A shell runs only from a system folder, which every
  run reads already ([ADR](2026-12-10-only-a-trusted-shell-runs-outside-the-sandbox.md)).
- **A toolchain folder is read where it resolves.** One the user links into `~/Documents` or
  another user's home reads that folder with no grant: the link is the user's own setting.
- **There is no `Closed` list.** `~/Documents`, `~/Desktop` and `~/Downloads` are shut with no
  grant, as the rest of the home is, and read under a grant of the home or of one of them. A
  read-write grant of one is held to the same write rules as any folder. `System`'s Files Deny
  holds Homebrew's `var` alone, which the closed-folder rules (`RuleClosed`, `RuleOverClosed`, the
  file tools' `Hidden.Closed`) still serve.
- **A read grant of the home or a folder above it draws the wide warning** as it is typed
  (`settings.Service.WideFolders`, `FolderGrantForm`). For a folder above the home it says that
  other users' files the account can read become readable. Until the form knows the wide
  folders, on load, through a reconnect or after a read that ran out of time, it takes no grant.

This amends the 2026-10-02 decision in its `Never` and `Closed` zones; the rest of it stands.

## Alternatives considered

- **Keep listing the homes.** It cannot see a home made later or a folder it cannot list, and it
  blocks a shared folder.
- **Refuse a grant of the homes' folder and the folders between it and the home, and drop any
  location Kubetail finds that resolves into another home.** It still allows `/home/bo`, so it
  only guards against a sweeping grant made by accident, which the wide warning already covers.
  It needs a notion of where homes sit, which differs by platform, and a rule on every location
  Kubetail finds.
- **Keep the documents folders closed.** A grant of the home then means less than it says, and
  the user learns of it only when a command fails.

## Consequences

- A sandboxed command reads whatever the system lets the user read under a folder they granted,
  other users' world-readable files included. The denied-always list is relative to the user's
  own home, so it does not cover another user's credentials. This is accepted: the user chose
  the grant, and their own terminal reads the same files.
- A grant of the home reads the documents folders, and whatever secrets the user keeps there.
- `/Users/Shared` and a folder inside another home can be granted like any folder.
- No run reads a folder to build its policy, so an unlistable homes' folder changes nothing.
- On macOS the documents folders are guarded by the system's privacy control (TCC), and a
  sandboxed command is charged to Kubetail. Its first read there after a grant can raise macOS's
  prompt for Kubetail. Settings says so beside a grant inside one of them, not beside a grant of
  the home.
- The wide warning is what a sweeping grant meets. Narrowing the wide folders, or its words for
  a folder above the home, is a security change.

## Revisit when

Kubetail runs a sandboxed command as an identity other than the user's, so the system's
permissions no longer stand for the user's.
