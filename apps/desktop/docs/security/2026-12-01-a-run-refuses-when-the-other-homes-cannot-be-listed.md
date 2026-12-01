# Security record — a run refuses when the other users' homes cannot be listed, 1 December 2026

**Subject:** the denied-always list names every other user's home by listing the folder the homes
sit in, `/home` on Linux and `/Users` on macOS. A folder that can be entered but not listed (mode
`0711`) made that list come back without the homes, and every sandboxed run read `/` with no
denial for them. The living model is [security-model.md](../security-model.md); the rows are
[SBX-3 and SBX-49](../security-model/sandbox-files.md#sbx-49), [PROC-40](../security-model/sandbox-process.md#proc-40)
and [CMD-92](../security-model/commands.md#cmd-92).

## What it changes

- **A denied-always list that cannot be built whole is no list.** `Sandbox.Never` and
  `Sandbox.System` answer `sandbox.ErrHomesUnlisted` when the homes folder cannot be listed, and
  never a list without the homes.
- **Nothing that leaves the sandbox starts then**: no Bash run (`could not start: other users'
  homes cannot be listed`), no executable probe, and no read of the login shell, for the launch,
  Refresh PATH or the import. The shell's refusal is the PATH's fault, which Settings shows.
- **Settings refuses once a read of the zones fails.** Its folder checks read a snapshot of the
  zones, taken on first use and by each store of the shell's `PATH`; Settings' groups of what
  every run reads are read afresh. Once any of these reads fails, every folder check refuses with
  the reason until a later one succeeds, and the lists Settings draws fail. A check already
  running refuses too when the failure lands before its last look at the reads. A store of the
  shell's `PATH` whose own read fails stores nothing, and no run's `PATH` is read. The file tools
  keep hiding the newest snapshot's lists.
- **The sandbox's own probe still runs**, with the other homes left out of its list. It runs a
  fixed command of Kubetail's, and refusing it would leave the machine with no sandbox, under which
  the login shell runs unconfined.

## What this record does not cover

Listing the homes another way, from the account database for example, when their folder cannot be
listed. On such a machine the sandbox refuses every run until the folder can be listed.

A snapshot taken before the folder became unlisted. The folder checks trust it until a read of the
zones fails, and nothing reads them on a schedule; a home made since the snapshot is missing from
it whether or not the folder can be listed
([#1924](https://github.com/kubetail-org/kubetail/issues/1924)).
