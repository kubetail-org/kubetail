---
title: Name the Local Server's binary kubetail-local-server
date: 2026-12-15
scope: cross-cutting
status: Accepted
amends:
  - [Each component keeps its files in a subfolder of the shared roots](2026-12-14-each-component-keeps-its-files-in-a-subfolder-of-the-shared-roots.md)
---

# Name the Local Server's binary kubetail-local-server

## Context

The binary the host starts, and every Linux package installs in `/usr/bin`, was `kubetail-server`.
Kubetail has three servers: the Dashboard, the Cluster API and the Local Server. Seen on its own,
in `/usr/bin`, a process list or a macOS keychain prompt, `kubetail-server` reads as the Dashboard.
The component is the Local Server in prose, in its folder `local-server/` and in its commit scope.

Inside their images the other components' binaries are the bare component name (`dashboard`,
`cluster-api`), since a container is a namespace of its own. The Local Server is the one component
installed onto a shared system.

## Decision

**A name the rest of the system sees is `kubetail-local-server`.** That is the binary, which on
macOS is also its signing identifier and so the identifier every keychain item trusts
(`scripts/check-macos-app.sh`), and the names it takes in a namespace the machine shares: the
default socket in the temp folder and the Windows named pipe
(`local-server/internal/lib/ipc`, `src-tauri/src/services/server/ipc.rs`).

**A name inside Kubetail's own folders stays `server`**: `<data>/server`, `<cache>/server`,
`server.lock`, `server.log` and the Unix socket `<runtime>/server-<host pid>-<n>.sock`. The folder
around it already says Kubetail.

## Alternatives considered

- **Keep `kubetail-server`.** It fits the 15 characters Linux keeps of a process name, but it names
  the wrong component to anyone who meets it outside the app.
- **A name of 15 characters or fewer, such as `kubetail-local`.** It drops the word that says what
  the binary is.
- **Rename the files too.** Every install would need its data folder and lock moved, and the
  cleanup scripts would need to know both layouts, for no gain a user sees.

## Consequences

- Linux keeps the first 15 characters of a process name, so `ps`, `top`, `/proc/<pid>/comm` and
  kernel messages show `kubetail-local-`, and `pgrep` and `pkill` match the binary only with `-f`.
- A macOS keychain item an earlier build stored trusts `kubetail-server`, so a build reads it as no
  credential and starts signed out, as after the last rename.
- The binary's name and the names of its files differ by design; a new name follows the rule above.
