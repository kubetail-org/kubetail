# Security record — The login shell runs outside the sandbox, 10 December 2026

**Subject:** the Local Server's four runs of the user's login shell (the launch read, Refresh PATH,
Import from shell and the shell snapshot) leave the sandbox. Each now has the access the user's
terminal gives the same startup files. The decision is [ADR: run the login shell outside the
sandbox](../../../../local-server/docs/adr/2026-12-10-the-login-shell-runs-outside-the-sandbox.md), which supersedes the
[record of 4 October](2026-10-04-the-login-shell-in-the-sandbox.md). The living model is
[security-model.md](../security-model.md) (PROC-40, PROC-43, CMD-69, CMD-72, CMD-92).

## What changes

- **No run of the login shell is confined.** `shellread.Read` starts the shell under the
  sandbox's forwarder (`sandbox.Unconfined`), which holds the Local Server's lifeline, changes into
  the home and applies no policy (`TestRunRunsTheShellWithWhatItIsGiven`,
  `TestTheSnapshotIsTakenOutsideTheSandbox`, `TestAnUnconfinedCommandRunsUnderTheLifeline`).
- **A startup file can write the home and reach the network** during Kubetail's run, as in a
  terminal (`TestAStartupFileWritesTheHome`).
- **Linux reads the login shell with or without a sandbox.** A provider key a startup file
  exports reaches the catalog, and Import from shell answers, on a machine with no sandbox
  (`TestNewReadsTheLoginShellWithNoSandbox`).
- **The agent sockets reach the shell.** `scrubbedEnv` passed `SSH_AUTH_SOCK` and the others
  already; the sandbox stripped them again. A startup file that starts an agent when none is set
  then finds the user's, rather than starting one the kill misses
  (`TestTheShellsEnvironmentIsScrubbed`).

## What holds it

- The environment reader (the launch read, Refresh PATH and the import) runs the account
  record's shell, never `$SHELL` (PROC-36), in a fixed environment with a timeout (PROC-37).
- The launch read and Refresh PATH read the `imported` allowlist and the provider keys alone
  (PROC-38).
- The import reads the shell's whole exported environment (`env -0`) into the Local Server's memory,
  then offers only names a sandboxed command may have. The values are kept for the request alone
  and never logged or set on the process (CMD-92).
- The snapshot runs the bash tool's shell, `$SHELL` when it is zsh or bash, else bash on `PATH`,
  in the process's environment, as every command outside the sandbox does (CMD-69).
- Every run starts only with an absolute home, and its context is checked as it enters the pool
  of bounded calls and again before the forwarder starts (`TestRunNeedsAnAbsoluteHome`,
  `TestRunStartsNoShellOnceItsContextEnds`). Its deadline bounds the start too, which a stalled
  lookup of the shell can hold; a shell that starts late is killed
  (`TestAStartThatOutlastsTheDeadlineIsATimeout`). The forwarder, not a fork of the Local Server,
  changes into the home, so a stalled home holds no copy of the lifeline. It is a session of its
  own, with stdin at `/dev/null`, and its process group is killed once the answer is read
  (`TestRunKillsTheShellsProcessGroup`). It starts under the forwarder with the process's
  lifeline, which kills the group when the Local Server dies while the shell runs, a crash or
  `SIGKILL` included (`TestAShellEndsWithItsServer`). The forwarder exits with the shell, so a
  process the shell left in its group lives until the run's kill, at the deadline at most, and
  past it if the Local Server dies first. The start runs in the sandbox's pool of bounded calls, so
  starts a stalled mount holds take slots, not descriptors or threads without end. A process a startup file moves out of the group
  (`setsid`, `set -m`) outlives the run. No shell output reaches a log.

## What widens

- **A user who never opens a terminal** first runs a harmful startup line, with full access, when
  Kubetail launches, where the sandbox kept it off the network and out of the home.
- **On macOS the shell is charged to Kubetail for privacy permissions.** If the user let Kubetail
  read a protected folder, a startup file reads it without a prompt and can now send it out.
  #2231 closes this.
- **On macOS the import can carry out a secret read from any file**, where the denied-always list
  was shut to the launch read's shell (CMD-72).

Each is accepted: the startup files are the user's own, and Kubetail already runs them with full
access for every command outside the sandbox.
