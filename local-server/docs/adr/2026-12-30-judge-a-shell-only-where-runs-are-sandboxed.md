---
title: Judge a shell only where runs are sandboxed
date: 2026-12-30
scope: local-server
status: Accepted
---

# Judge a shell only where runs are sandboxed

## Context

Kubetail runs two shells [outside the sandbox](2026-12-10-the-login-shell-runs-outside-the-sandbox.md):
the account's login shell, for the user's environment, and the bash tool's.
[Only a trusted shell runs outside the sandbox](2026-12-10-only-a-trusted-shell-runs-outside-the-sandbox.md)
refused either one when the user could change it, since a sandboxed command with a write grant over
it could too, and would then run code outside the sandbox at the shell's next launch.

On a machine with no sandbox that protects nothing: a command there already runs as the user. The
bash tool judged no shell there, but the login shell was judged everywhere, because it was read
before the sandbox was probed. A user whose login shell is their own had the system shell's
environment read in its place, for no gain.

## Decision

**A shell is judged only where runs are sandboxed.** `app.New` probes the sandbox (`findSandbox`),
then reads the login shell (`readUserEnv`). With a sandbox, `builder.trusted` is
`sandbox.TrustedShell`. With none it is nil, which passes every shell, for the login shell
(`userenv.AccountShell`) and the bash tool (`bash.New`) alike.

**The probe takes nothing from the user's environment that the login shell sets**, so it can come
first. It finds its programs by absolute path and gives the command it runs a fixed `PATH`.

**Settings names a login shell passed over only where one can be.** `Runtime.UntrustedShell` is nil
with no sandbox, so `sandboxUntrustedShellGet` answers null.

Where runs are sandboxed, the rule is as it was:

- **A shell runs outside the sandbox only if the user cannot change it.** `sandbox.TrustedShell`
  passes a native binary in a System folder, spelled by a clean absolute path, that the user cannot
  write, reached only through folders and links they cannot write. A walk that fails trusts nothing.
- **Each launch asks again**: the login shell at every lookup, the bash tool's before its snapshot
  and each command outside the sandbox.
- **A shell passed over gives way to the system's own of the same name**, then to the platform's.

AWS's `credential_process` runs under `/bin/sh` while `TrustedShell` passes it, with or without a
sandbox: it is the system's own on any machine.

## Alternatives considered

- **Read the login shell unjudged, probe, and read it again judged if there is a sandbox.** The
  first read would run a shell a sandboxed command may have changed, which is the attack the check
  is for.
- **Read it judged, probe, and read it again unjudged if there is none.** It is safe, but it runs
  two shells and lays one's environment over the other's on macOS.
- **Keep judging it everywhere.** It costs a user their environment and protects them from nothing.

## Consequences

- With no sandbox, a Homebrew zsh or bash, a fish or a shell under the home is read as the user's
  terminal runs it, and Kubetail run as root reads a login shell.
- With no sandbox, a nushell user's own `nu` is read. As with a `nu` the system ships, it answers
  its `PATH` alone: no provider key, and an import from it is refused as unsupported.
- **The order in `app.New` is load-bearing twice**: the probe before the login shell, and the login
  shell before anything that reads the environment, since it sets it on macOS. A probe that came to
  need the user's environment would break the first.
- A machine whose probe fails is one with no sandbox. Its commands run as the user after an
  approval, so an unjudged shell opens nothing more.
- What the earlier decision leaves open where runs are sandboxed still stands: the startup files are
  covered by `NoWrite`, which is curated; the program's loader and libraries are not judged; and
  adding a System location widens which shells can run.

## Revisit when

Users of a shell the system does not ship ask for their environment where runs are sandboxed: read
a digest of the shell at an explicit step the user takes, rather than loosen the rule.
