---
title: The login shell reads its startup files and read grants alone
date: 2026-12-03
scope: sidecar
status: Accepted
---

# The login shell reads its startup files and read grants alone

## Context

The [login-shell ADR](2026-10-04-the-login-shell-runs-in-the-sandbox.md) ran the launch, Refresh
PATH and *Import from shell* shells under a policy that read everything but Kubetail's
directories and the denied-always list. A startup file could read any file the user can: a
project, another user's home where the system allowed it, a secret at a path the list does not
name. Its answer leaves the sandbox: the `PATH` reaches every run, and on macOS the imported
variables reach the sidecar. Issue #1928 asked for folder access that is closed by default. A
prototype (PR #1943) showed that a shell's startup files are a short list per shell, and that
what they load beyond it is the user's to name.

## Decision

**`loginshell.Confined` reads what every run reads (`Sandbox.System`), the shell's startup files
(`Sandbox.Startup`) and the eligible grants (`settings.Store.StartupFolders`), never `/`.**
`Startup` names each shell's files and folders in `lists*.go` (`Lists.Startup`), under the home or
where an absolute `ZDOTDIR` or `XDG_CONFIG_HOME` inside the home moves them; the scrubbed
environment passes those two variables only as `sandbox.RelocationOf` keeps them. Each startup
path is `NoWrite`. A startup file that is a link opens its target alone. An eligible grant is an
always, read-only folder grant that no write grant, always or a chat's, overlaps in either
direction. `app.build` opens `app.db` before the launch's shell, so the grants are read first;
grants that cannot be read start no shell. The shell starts in its `TMPDIR`, since its home is in
its sandbox only when a startup file there is.

**The snapshot's shell keeps its home** (SBX-27): `loginshell.Snapshot` reads `Confined`'s reads
and the home whole, the denied-always list included, since only commands outside the sandbox,
which read the home themselves, source its answer. A home that is the homes' folder, or holds it,
reads only its startup files there.

**Settings shows the startup reads** in a *Login shell* group (`SandboxReads.startup`), with each
folder a startup link leads into that no eligible grant holds (`startupSuggestions`), whose Add
makes it an always, read-only grant.

This replaces the login-shell ADR's "everything readable" for the launch, refresh and import
shells, and its whole-disk read for the snapshot. The rest of that ADR stands.

## Alternatives considered

- **Keep reading everything and ignore what startup cannot read.** It keeps every profile
  working, but the shell's answer leaves the sandbox, so what it can read is what Kubetail
  discloses.
- **Watch what the shell opens and suggest it.** It needs a tracer on each platform and runs the
  shell twice; a link's target is known before the launch, which covers the common dotfiles case.
- **Read a read-write grant too.** A run that can write the folder could plant what the next
  launch runs outside the sandbox.

## Consequences

A profile that sources a file outside its startup paths, through no link, loses that line until
the user grants its folder read-only; the shell still answers, and its `PATH` is used. Adding a
startup location is a security change, as adding any location is. `Confined` is the one place
that builds the launch shell's reads; `Startup` is the login shell's alone, never `System`'s.

## Revisit when

A shell Kubetail supports gains a startup location the lists do not name, or the snapshot's
answer starts to reach a sandboxed run.
