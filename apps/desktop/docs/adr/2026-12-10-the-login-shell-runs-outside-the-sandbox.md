---
title: Run the login shell outside the sandbox
date: 2026-12-10
scope: local-server
status: Accepted
---

# Run the login shell outside the sandbox

## Context

The Local Server runs the user's login shell four times: the launch read (`PATH`, the provider keys and,
on macOS, the allowlisted variables), Refresh PATH, Import from shell, and the shell snapshot that
commands outside the sandbox source. Since [Run the login shell in the
sandbox](2026-10-04-the-login-shell-runs-in-the-sandbox.md), each ran in the sandbox where the
machine had one: no network, Kubetail's directories and the denied-always list shut, one scratch
`TMPDIR` to write.

The threat that confinement answered is a startup file changed to do harm. It protects little
against it. The same line runs with full access the next time the user opens a terminal, and
inside Kubetail too: a command outside the sandbox is `<shell> -c`, which reads `~/.zshenv`, and
it sources the snapshot. The security model already says Kubetail does not defend the user
against their own account.

It cost a lot. Startup files that write the home failed: quietly for `~/.zcompdump` and history,
fatally for a nushell that cannot write its state. A start the sandbox refused read nothing, and
on macOS lost the environment import with the `PATH`. Behaviour depended on the sandbox: Linux with
no sandbox skipped the launch read, so a provider key exported in `~/.zshrc` reached Kubetail
with bwrap and not without, and Import from shell was refused. `app.New` had to probe the sandbox
before the shell ran, and `shellread` carried a policy, a per-run `TMPDIR` and three fault
reasons for this alone.

## Decision

**Kubetail's run of the login shell has the access the user's terminal gives the same files.**
`shellread.Read` starts every run unconfined in the home, in a session of its own, under the
sandbox's forwarder holding a lifeline (`sandbox.Unconfined`), so the shell's process group is
killed once the answer is read, or when the Local Server dies while the shell runs. No policy
applies. The forwarder changes into the home, and the start runs in the sandbox's pool of
bounded calls, since a stalled mount can hold either. `userenv.New` takes only the shell lookup, and `tools/bash`'s `launchDump` runs the snapshot the same way.

**Linux reads the login shell at launch, and imports from it, with or without a sandbox.** macOS
did already. Windows reads no environment from a login shell; its snapshot runs Git Bash, which
never ran in a sandbox.

What stays for the environment reader (the launch read, Refresh PATH and the import): the
account's shell, never `$SHELL`; `scrubbedEnv`, which now delivers the agent sockets the sandbox
used to strip; the `imported` allowlist. What stays for every run: stdin at `/dev/null`, the
timeout, the read to the marker, and no shell output in a log. The snapshot keeps its own shell,
the tool's (`$SHELL` when it is zsh or bash, else bash on `PATH`), and the process's environment
plus `DISABLE_AUTO_UPDATE`. `app.New` runs the shell before the sandbox's probe, which
reads `PATH` on macOS, and before anything else that reads the environment.

**Two risks are accepted.**

- A user who never opens a terminal first runs a harmful startup line, with full access, when
  Kubetail launches.
- On macOS every process the Local Server starts outside the sandbox is charged to Kubetail for
  privacy permissions (TCC). If the user let Kubetail read Documents, a startup file reads it
  without a prompt, and can now send it out.

Both are the user's own files, which Kubetail already runs with full access for every command
outside the sandbox.

## Alternatives considered

- **Narrow the sandbox to the startup files and the granted folders** (the folder-access stack's
  first steps). It makes the confinement tighter, and so breaks more startup files, while the
  same files still run unconfined in every command outside the sandbox.
- **Keep the sandbox for the launch read alone.** Its answer reaches the sandbox's `PATH` and, on
  macOS, the Local Server's process; but the snapshot and every command outside run the same files
  unconfined, and the costs above all stay.

## Consequences

A startup file behaves in Kubetail as in the user's terminal: it writes the home, reaches the
network and starts the agent it would. A launch on Linux with no sandbox reads the provider keys,
and the Local Server answers an import there; the webview offers none, since an imported variable
reaches only sandboxed commands. `shellread` applies no sandbox policy, the run folders hold no
login shell `TMPDIR`, and the sandbox's probe no longer has to come first in `app.New`.

The order that remains is load-bearing: the login shell runs before anything that reads the
environment, since `setShellEnv` changes it on macOS.

## Revisit when

The TCC risk is closed: the Local Server starts every process outside the sandbox as its own
responsible process on macOS ([ADR](2026-12-10-start-every-process-outside-the-sandbox-disclaimed.md)).
Revisit if that ever stops holding.
