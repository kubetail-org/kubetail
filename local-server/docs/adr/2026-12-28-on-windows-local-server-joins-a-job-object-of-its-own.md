---
title: On Windows, Local-Server joins a Job Object of its own
date: 2026-12-28
scope: local-server
status: Accepted
---

# On Windows, Local-Server joins a Job Object of its own

## Context

[Start every process outside the sandbox through one function](2026-12-10-start-every-process-outside-the-sandbox-through-one-function.md) ties each process Local-Server starts outside the sandbox to Local-Server's life. On Unix, `outside.Command`'s forwarder does it. On Windows, `Command` was a plain `exec.CommandContext`, and only a Bash command ended with Local-Server, through the Job Object `tools/bash` puts it in.

#2241 measured the rest on Windows 11. A helper that hangs, started through `outside.Command` as `az`, `gh auth token`, `gcloud` or `bash --version`, outlived a Local-Server ended with `TerminateProcess`. Windows ends a child with its parent only when a Job Object ends it. The real `az` and `gcloud` are `.cmd` shims, so what is left behind is a tree: `cmd.exe` and the Python under it. Git for Windows' `bin\bash.exe` starts a second `bash.exe` (`usr\bin\bash.exe`) and a `conhost.exe`.

On Windows today the starts that can outlive Local-Server are `bash --version`, the kubeconfig exec plugins that client-go starts itself, and the browser opener. `builtCloudPlatforms` returns none off Unix, so `az`, `gh` and `gcloud` are not started on Windows. Any of them may be later.

A Job Object per helper inside `outside.Command` would need the helper in its Job Object before it can start anything. `exec.Cmd` never hands out the main thread, and `syscall.SysProcAttr` has no Job Object field. So that means calling `CreateProcess` directly, as `tools/bash` does, and rebuilding what callers use from `exec.Cmd`. It would also leave the exec plugins and anything else not started through `Command` untied.

## Decision

**Local-Server puts itself in a Job Object at start** (`outside.JoinJobObject`). The Job Object's limits are `KILL_ON_JOB_CLOSE` and `BREAKAWAY_OK`, never `SILENT_BREAKAWAY_OK`. Every process Local-Server starts inherits the Job Object, and so does every process those start. When Local-Server ends, however it ends, the kernel closes the Job Object's last handle and ends everything in it. The handle is never inherited and never closed: whatever holds it keeps the Job Object open.

`main` calls it right after the `sandbox.Main` and `outside.Main` dispatch and the `--version` answer, before anything starts a child. A Job Object Local-Server is already in holds this one nested; on Windows 8 and later the assignment does not fail for that. If it fails anyway, Local-Server logs a warning and runs on, with its children untied as before.

`JoinJobObject` is never called from `outside.Main`, which every test binary runs. A test that needs the Job Object starts the test binary again as a starter, which joins it (`outsidetest`, Windows).

**The browser opener breaks away** (`outside.OpenURL` starts `rundll32` with `CREATE_BREAKAWAY_FROM_JOB`). When the default browser is not running, the browser `rundll32` starts is the opener's descendant, and it must outlive Local-Server.

**The Bash tool keeps its own Job Object.** It nests inside Local-Server's. `TerminateJobObject` on the inner Job Object ends only the command's tree, and closing the inner Job Object's handle still kills what is left in it.

Each Windows helper has a test, named for the property, that ends a starter in the Job Object with `TerminateProcess` and requires that nothing the helper started runs on: `az`, `gh auth token`, `gcloud` and `bash --version`. A further test cancels a Bash command inside a starter's Job Object and requires that the command's tree ends and the starter lives.

## Alternatives considered

- **A Job Object per helper inside `outside.Command`.** It needs a suspended `CreateProcess` and a rebuilt `exec.Cmd` for every caller, and covers only what starts through `Command`: not the exec plugins.
- **Leave it, since the cloud helpers are not wired on Windows.** `bash --version` and the exec plugins run on Windows today, and a hung one outlives Local-Server.

## Consequences

Every process Local-Server starts on Windows ends with it, the exec plugins included, unless it breaks away. A Bash background task already ended with its own Job Object's handle, so nothing a user relies on starts dying.

A child that starts with `CREATE_BREAKAWAY_FROM_JOB` leaves the Job Object. A user's command that does so outlives Local-Server, as a process started through a broker outside the Job Object (a scheduled task, WMI, `ShellExecute`) already did. Breakaway leaves each Job Object up the chain that allows it and stops at the first that forbids it, without failing. So if something ever starts Local-Server inside a Job Object that forbids breakaway, the browser lives and dies with that Job Object. The released desktop app starts Local-Server in no Job Object.

The spike measured Windows 11 on ARM64. CI runs the tests on Windows Server.

## Revisit when

The desktop host starts Local-Server inside a Job Object of its own that forbids breakaway, or a Windows release refuses a process's self-assignment to a nested Job Object.
