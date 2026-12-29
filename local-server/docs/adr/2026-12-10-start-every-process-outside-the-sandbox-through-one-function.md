---
title: Start every process outside the sandbox through one function
date: 2026-12-10
scope: local-server
status: Accepted
amended_by:
  - 2026-12-10-the-forwarder-of-a-command-outside-the-sandbox-lives-in-outside.md
  - 2026-12-28-on-windows-local-server-joins-a-job-object-of-its-own.md
---

# Start every process outside the sandbox through one function

## Context

Local-Server starts processes outside the sandbox at several sites: the login shell's read
(`shellread`), the Bash tool's commands outside the sandbox, background tasks included,
`bash --version`, `az`, `gh`, `gcloud`, an AWS `credential_process`, and the account lookups
(`getent`, `dscl`). Only the login shell's read was tied to Local-Server's life: it started under
the sandbox's forwarder holding a lifeline, through `sandbox.Unconfined`. Every other site called
`exec.CommandContext` itself.

#2238 measured what that costs on Linux and macOS. When Local-Server died by `SIGKILL`, a command
started with a plain `exec` died only if it wrote output after the death and took `SIGPIPE`. A
quiet command, one that ignored `SIGPIPE`, and anything a command put in the background lived on:
a hung `az`, a background `kubectl port-forward`, a `sleep` a command left behind. Nothing in
Kubetail could stop or read them once Local-Server was gone. The Tauri host kills Local-Server's pid
alone.

A sandboxed run already ended with Local-Server through the lifeline, and every Bash command on
Windows through its Job Object. #2231 also needs one place that every start outside the sandbox
goes through, to add the macOS disclaim.

## Decision

**A process outside the sandbox starts through `outside.Command(ctx, dir, name, args...)`**
(`internal/run/outside`), and one inside it through `sandbox.Sandbox.Command`. Each caller keeps
its own read, stop and timeout logic: they share the start, not the loop.

On Unix, `Command` answers an `*outside.Cmd`, an `*exec.Cmd` that starts the sandbox's forwarder
(`sandbox-init`, its command line from `sandbox.OutsideArgs`) with no policy, in a process group of
its own, and two pipes of the command's own:

- **The control pipe.** Local-Server holds its write end, and the forwarder reads it before
  anything that can stall. `Stop` writes a byte the forwarder turns into `SIGTERM` to the
  command's group, `Kill` one it turns into `SIGKILL`; `Kill` is the command's `Cancel`. The pipe's
  end is a kill too: the write end closes when Local-Server ends, however it ends. A pipe keeps
  what was written until it is read, so a stop that comes before the forwarder reads is not lost,
  and nothing addresses the forwarder by its pid, which `Wait` may have freed.
- **The started pipe.** The forwarder writes one byte once the command has started, or the line
  saying why it could not, there alone, so a stderr nobody reads yet never holds it back. `Start`
  returns then, with that line as its error, so a caller tells a command that never ran from one
  that exited 125. A start that `StartContext`'s context outlasts returns that context's error at
  once and kills the command; the forwarder is reaped once it exits, so a start held in an exec on
  a stalled mount never holds its caller past that deadline. The command's own context ending
  during the start kills it, as exec's `Cancel` would, and `Start` still waits for the forwarder's
  answer: a command that started is reported as started, and its caller records the stop.

The forwarder changes into `dir` itself, so a directory on a stalled mount holds the forwarder,
which a kill ends at once. It starts a holder, `/bin/sh` reading a pipe, as the leader of a process
group of its own, then the command in that group: on macOS an interactive login shell that leads
its group turns job control on and moves each background job out of it. When
the command exits first, the forwarder kills its group, then reaps it and exits with its code,
since once the forwarder is gone nothing would end what it left. The forwarder stays outside the
group it kills, so it kills the group by its id, never a process by a pid read from the process
table, which may have been reused. The group's id is the holder's pid, which names nothing else
until the holder is reaped: the forwarder waits for the command's exit without reaping it
(`waitid` with `WNOWAIT`, libSystem's on macOS), signals the group only before that reap, under
one lock, and reaps the holder last. A kill before the fork ends the forwarder at once. One during the fork and exec is
kept until the command's pid is known, then kills its group: the command can run before the fork
returns. On Linux the command also dies with its forwarder (`Pdeathsig`).

`Cmd`'s `Start`, `StartContext`, `Run`, `Output` and `Wait` are its own, and a command runs only
through them. `Start` makes the pipes, so a command never started holds no descriptor. `Cmd`'s
`WaitDelay`, and its context ending, bound only the copy of output that a descendant outside the
group holds: exec's would kill the forwarder, the one process that can end the group. A copy whose
writer refuses the output closes its pipe, so the command gets `EPIPE` rather than a full pipe,
and `Wait` answers the writer's error. A `credential_process` runs through a provider of the
Local-Server's own on `Output`, which reads the helper's answer as the AWS SDK's does.

A program that is missing is the error `Command` answers, as `exec.Command`'s is.

On Windows, `Command` answers `exec.CommandContext`'s command in an `*outside.Cmd`. The Windows
Bash start keeps its own Job Object, which needs `CreateProcess` called directly and so cannot
return an `*exec.Cmd`.

**The forwarder keeps the core size at zero for a command outside the sandbox.** A core of `az`,
`gh`, `gcloud` or a `credential_process` holds the user's tokens, and Local-Server keeps none of
their output. A user who needs a core runs the command in their terminal.

**A background task outside the sandbox ends with the app**, as a sandboxed one does. The Bash
tool's prompt says so, and so does the security model.

Two starts stay outside `outside.Command`: `open` in `lib/oauth/browser`, which the layering keeps
from importing `run`, and the kubeconfig `exec` plugins, which client-go starts itself.

Each site has a test, named for the property, that kills the starting process with `SIGKILL` and
requires that nothing of the command's group runs on (`outsidetest.RequireEndsWithItsStarter`).

## Alternatives considered

- **Leave the lifeline in `sandbox` and rename `Unconfined`.** Code that never runs in a sandbox
  would still import the sandbox for its start, and nothing would make the other sites use it.
- **A `lifeline` package that `sandbox`, `shellread` and `tools/bash` import.** It shares the
  mechanism but leaves each site to build its own start, so #2231's disclaim would land at every
  site.
- **One interface over the forwarder and the Windows Job Object.** The Job Object start cannot
  return an `*exec.Cmd`, which every Unix caller reads and changes.
- **A cgroup on Linux.** A command that calls `setsid` escapes a process group but not a cgroup.
  It would cover Linux alone, since macOS has none.

## Consequences

A command outside the sandbox no longer outlives Local-Server, whether it is quiet, ignores
`SIGPIPE` or runs in the background. A user who started a dev server or a port-forward as a
background task loses it when Kubetail quits or crashes. A process `az`, `gh`, `gcloud` or a
`credential_process` leaves in its group dies when the helper exits, as one a Bash command leaves
did already.

Every start costs two more processes, the forwarder and the holder. Starting `/bin/sh -c true`
through a test binary's forwarder, holder included, adds about 2 ms on an idle Linux arm64
machine; without the holder it added 7 to 11 ms on a loaded one. #2238 measured about 35 ms on an M3
Mac with a test binary standing in for Local-Server; the figure with the signed Local-Server is still to
be measured.

The forwarder relays a command's exit code: a command killed by a signal reads as 128 plus the
signal, as a shell reports it. One killed by `SIGKILL` kills the forwarder the same way, so a
caller tells a kill from an exit of 137.

A caller stops a command through its `Cmd`, never by its pid or group: neither is the
forwarder's. A caller that replaces `SysProcAttr` keeps `Setpgid` or `Setsid`, so the forwarder
stays out of Local-Server's terminal signals. A process that leaves the command's group, by
`setsid` or, on macOS, by `posix_spawn`, survives. A kill that comes while the exec reads a
program on a stalled mount lands once the exec returns. The group outlives a forwarder killed
first: on Linux the command dies with it (`Pdeathsig`) but its descendants do not, and on macOS
nothing does.

The forwarder outlives the command while it kills the group and reaps, so a stop can reach it
after the command has exited. At the command's exit the forwarder writes on the started pipe
whether the command had exited when it took the first stop or kill, asking the kernel, and
`Cmd.ExitedFirst` reads it: a Bash command or background task that had exited answers its own
exit, not a stop. One that exits on its own between that check and the signal reads as stopped. `Command` looks the program up in the
Local-Server, before any forwarder exists, so a lookup on a stalled mount holds its caller: the login
shell's runs in the sandbox's pool of bounded calls, a Bash command's does not.

## Revisit when

A command outside the sandbox is found escaping its group in practice: a cgroup on Linux would then
be worth its cost.
