---
title: Only a trusted shell runs outside the sandbox
date: 2026-12-10
scope: local-server
status: Superseded by [judge-a-shell-only-where-runs-are-sandboxed](2026-12-30-judge-a-shell-only-where-runs-are-sandboxed.md)
---

# Only a trusted shell runs outside the sandbox

## Context

Kubetail runs two shells [outside the sandbox](2026-12-10-the-login-shell-runs-outside-the-sandbox.md):
the account's login shell, for the user's environment, and the bash tool's, for its snapshot. A
sandboxed command that could change either one, or a file it loads, would run code outside the
sandbox the next time the shell ran. A read-write folder grant is the only way a command writes
outside its own folders.

The first design fenced the shell: each write check worked out the shell's install folders and
refused a grant over them. It followed the shell's links by hand, guessed the install folder from
a `bin`, and read both shells at every check. Each review found another layout it got wrong: a
link whose target left its folder through `..`, a chain as long as the walk's cap, a link that
dangled for a moment, an `etc` linked elsewhere. The set of layouts has no end.

A second design trusted a shell by where it lay: in a folder every run reads, which no grant
may write. It still rested on Kubetail's own path checks, and a file the user owns has ways round
any of them: a second name in a granted folder, removed after the write; a second mount of its
folder; a toolchain folder made after the grant.

## Decision

**A shell runs outside the sandbox only if the user cannot change it.** A sandboxed run has at
most the user's access to a file, so what the user cannot write, no run can, whatever a grant, a
second name or another mount says. `sandbox.TrustedShell` passes a shell that:

- is spelled by a clean absolute path, with no `..`;
- leads, with every link followed in the kernel's order (`realpath.Followed`), to a program the
  user cannot write: they do not own it, its mode gives them no write, the kernel refuses them
  one, and it carries no ACL that could give it: none on Linux, none with an entry that allows
  on macOS, where the system's own folders carry deny entries. The mode and the ACL are read apart from the kernel's
  answer, which a read-only mount turns to no while another mount of the same file stays
  writable;
- is reached only through folders the user cannot write: each one above the program and above
  each link on the way;
- follows no link whose target has a `..` after a name, which climbs from a folder the walk does
  not check;
- is a native binary (ELF on Linux, Mach-O on macOS), not a script, whose interpreter is what
  runs; and
- is spelled in a System folder, as each link on the way is, and lies in one as the sandbox draws
  it, outside what no run reads, as each link does, so the sandbox runs it too.

A walk that fails trusts nothing, and a path that cannot be read counts as writable. The grant
checks know nothing of shells.

**Each launch asks again.** The login shell is judged at every lookup. The bash tool keeps its
shell and asks before each launch outside the sandbox, its snapshot's and a command's, under the
caller's context. `bash.New` searches for its shell within `findShellTimeout`.

**A shell passed over gives way to the system's own of the same name**, which reads the same
startup files. `userenv.AccountShell` takes the account record's shell, then `/bin/<name>`, then
the platform's own (`/bin/zsh` on macOS, `/bin/bash` then `/bin/sh` on Linux).
`userenv.UntrustedShell` names a record's shell passed over, which Settings shows under the
`PATH` (`sandboxUntrustedShellGet`). `bash.New` takes `$SHELL`, then `/bin/<name>`, then bash on
`PATH`, then `/bin/bash`, on a machine with a sandbox.

**AWS's `credential_process` runs under `/bin/sh`**, never an `sh` that `PATH` names, and only
while `TrustedShell` passes it.

Examples: `/bin/zsh` and a distribution's `/usr/bin/fish` run. A Homebrew zsh gives way to
`/bin/zsh` and a Homebrew bash to `/bin/bash`. A Homebrew fish and `~/.cargo/bin/nu` give way to
the platform's shell.

## Alternatives considered

- **Fence the shell's install folders in each write check.** It must name every folder any shell
  depends on, for any layout, and relate two sets that both change: the grants and the shells.
- **Trust a shell by its folder**, one every run reads and no grant writes. The user's own file
  has names and mounts no path check sees, and its past writes leave no trace.
- **Keep a digest of a shell the user owns.** It needs a trusted first reading, and a new one at
  each upgrade.
- **Refuse to read the environment from an untrusted shell.** The user would get the default
  `PATH` and no import. The platform's shell still reads most of what a login sets.
- **Run the shell at its resolved path.** A shell that reads its own name, such as busybox's
  `sh`, would not start.

## Consequences

- A shell the user installed themselves is not run: Homebrew's, whose prefix the user owns, and
  any under the home. A zsh or bash user keeps their startup files under the system's shell; on
  macOS that bash is 3.2. A fish or nushell user gets the platform shell's `PATH`, reads why in
  Settings, and can type their `PATH`.
- Run as root, Kubetail trusts no shell, since root writes every file.
- **What is protected is the program and the path to it.** The startup files it reads are the
  user's own and are covered by `NoWrite`, which is curated.
- **What an administrator installed is trusted to load nothing the user writes.** The program's
  loader and libraries and a foreign binary format's interpreter (`binfmt_misc`) are not
  judged.
- When the bash tool's search for its shell runs out of time, Settings says no shell was found.
- A file is judged as it is now. One a run already holds open for writing, then installed in
  place with a new owner and mode, passes; an installer that writes a new file does not leave
  this open.
- A shell under a path the home's `Never` list reaches through a link is trusted, though no run
  reads it: the bash tool then fails to start it.
- The login shell is judged with or without a sandbox, since it is read before the sandbox is
  probed. The bash tool's is judged only where runs are sandboxed.
- **Adding a System location widens which shells can run outside the sandbox.**

## Revisit when

Users of a shell the system does not ship ask for their environment: read a digest of the shell
at an explicit step the user takes, rather than loosen the rule.
