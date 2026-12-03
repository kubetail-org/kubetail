---
title: The login shell reads its startup files and read grants alone
date: 2026-12-03
scope: sidecar
status: Accepted
---

# The login shell reads its startup files and read grants alone

## Context

Kubetail runs the user's login shell at launch, on Refresh PATH and on *Import from shell*. The
[login-shell ADR](2026-10-04-the-login-shell-runs-in-the-sandbox.md) ran those shells under a
policy that read everything but Kubetail's directories and the denied-always list. A startup
file could read any file the user can: a project, another user's home where the system allowed
it, a secret at a path the list does not name.

What the shell answers leaves the sandbox: the `PATH` reaches every run, and on macOS the
imported variables reach the sidecar. Issue #1928 asked for folder access that is closed by
default.

A prototype (PR #1943) watched the shell to name the startup files it could not read. It worked
on Linux but needed a seccomp supervisor in the sidecar, and it was never measured on macOS. So
Kubetail fixes the list of startup reads before the shell starts, and the user names what lies
beyond it.

## Decision

**`shellexec`'s `confinedStart` reads what every run reads (`Sandbox.System`), the shell's startup files
(`shellstartup.Reads`) and the eligible grants (`foldergrants.StartupFolders`), never `/`.**

- **The startup files are a list per shell** (`run/shellstartup`): `~/.zshrc` and
  its siblings for zsh, `~/.bash_profile`, `~/.bash_login` and `~/.profile` for bash. Each
  startup path is `NoWrite`.
- **`ZDOTDIR` and `XDG_CONFIG_HOME` move the list only when absolute and inside the home.** The
  scrubbed environment passes the two variables only as `shellstartup.RelocationOf` keeps them, so
  the shell looks where the sandbox opened.
- **A startup file that is a link opens its target alone.** With `~/.zshrc` linked to
  `~/dotfiles/zshrc`, that file loads and `~/dotfiles/aliases.zsh` stays closed.
- **An eligible grant is an always, read-only folder grant that no write grant overlaps.** The
  write grant may be an always one or a chat's, and may hold the folder or sit inside it. A
  read-only grant of `~/work/shell` is not read while a chat can write `~/work`.
- **Each grant passes the stored grant's check** (`foldercheck.CheckStored`) as the shell's
  policy is built. One that has moved or become a link is left out, as a run leaves it out.
- **The grants are read before the shell starts.** `app.build` opens `app.db` before the
  launch's shell, and grants that cannot be read start no shell.
- **The shell starts in its `TMPDIR`.** Its home is in its sandbox only when a startup file
  there is.

**The snapshot's shell keeps its home** (SBX-27). `snapshotStart` reads what `confinedStart`
reads and the whole home, the denied-always list included. Only commands outside the sandbox
source its answer, and they read the home themselves. A home that is the homes' folder, or
holds it, reads only its startup files there.

**Settings shows the startup reads** in a *Login shell* group (`SandboxReads.startup`). It also
suggests each folder a startup link leads into that no eligible grant holds
(`startupSuggestions`); Add makes that folder an always, read-only grant.

This replaces the login-shell ADR's "everything readable" for the launch, refresh and import
shells, and its whole-disk read for the snapshot. The rest of that ADR stands.

## Alternatives considered

- **Keep reading everything and ignore what startup cannot read.** It keeps every profile
  working, but the shell's answer leaves the sandbox, so what it can read is what Kubetail
  discloses.
- **Watch what the shell opens and suggest it.** It needs a tracer on each platform and runs the
  shell twice. A link's target is known before the launch, which covers the common dotfiles
  case.
- **Read a read-write grant too.** A run that can write the folder could plant what the next
  launch runs outside the sandbox.

## Consequences

- A profile that sources a file outside its startup paths, through no link, loses that line
  until the user grants its folder read-only. `source ~/work/shell/setup.sh` is skipped as a
  missing file is; the shell still answers, and its `PATH` is used.
- Adding a startup location is a security change, as adding any location is.
- `confinedStart` is the one place that builds the launch shell's reads. `Startup` is the login
  shell's alone, never `System`'s.

## Revisit when

A shell Kubetail supports gains a startup location the lists do not name, or the snapshot's
answer starts to reach a sandboxed run.
