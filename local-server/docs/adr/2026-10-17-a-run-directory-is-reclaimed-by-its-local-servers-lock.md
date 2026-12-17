---
title: Reclaim a gone Local-Server's run directories by its lock, not its pid
date: 2026-10-17
scope: local-server
status: Accepted
---

# Reclaim a gone Local-Server's run directories by its lock, not its pid

## Context

This decision predates this file and was recorded in `local-server/CLAUDE.md`. Each sandboxed bash
run makes a directory under `<runtime>/runs/<pid>-*` (its kubeconfig and proxy socket) and a
`TMPDIR` under `<cache>/tmp/<pid>-*`. A Local-Server that crashes leaves them behind, and a crashed
run's `TMPDIR` can hold a whole build. The next Local-Server has to tell a dead Local-Server's entries from
a live one's: two Local-Server processes can run side by side (dev and release, or a restart overlapping).

## Decision

A Local-Server is gone when it no longer holds its lock (`internal/run/rundir/lock_unix.go`).
`newSandboxDirs` takes `<pid>.lock` in each of `runs/` and `tmp/` with `flock` before making
anything there (`rundir.HoldLock`, once per process, held until exit). The app's sweep at start
(`sweepRunFolders`), on a goroutine of its own, takes each `<pid>`'s lock it can, removes that
pid's directories while holding it, then the lock file. A Local-Server that waited on a sweep's hold
takes the lock again when the sweep removed the file.

## Alternatives considered

**Ask whether the pid is alive.** A pid passes to later processes, across a reboot too, so a
reused pid would keep a gone Local-Server's directories forever, or a live unrelated process would be
mistaken for a Local-Server. A lock dies with the process that holds it.

## Consequences

The sweep runs off the startup path, since `build` runs before `READY`. Every directory a run makes
must be made after the lock is held, or a sweep can take it from under the run.
