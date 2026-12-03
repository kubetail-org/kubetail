# Security record — default-deny folder access, 3 December 2026

**Subject:** the login shell's sandbox reads its startup files and the read grants it may load,
not the whole disk, and other users' homes are closed by their folder rather than by a list.
Decisions: [the login shell reads its startup files and read grants
alone](../adr/2026-12-03-the-login-shell-reads-its-startup-files-and-read-grants-alone.md),
[close other users' homes by their folder](../adr/2026-12-03-close-other-users-homes-by-their-folder-not-by-listing-them.md).
It narrows [the login shell in the sandbox](2026-10-04-the-login-shell-in-the-sandbox.md) and
[path grants](2026-10-04-path-grants.md). The living model is
[security-model.md](../security-model.md).

## What it narrows

**The launch, Refresh PATH and *Import from shell* shells** read what every sandboxed run reads,
their shell's startup files and the always, read-only grants no write grant overlaps. They read no
other file of the user's, and none of another user's. Their answer leaves the sandbox, so a
startup file can no longer pass on a file it reads elsewhere.

**The snapshot's shell** keeps its read of the home, the denied-always list included, for
commands outside the sandbox alone, and no longer reads `/`. A home that holds the homes' folder
reads only its startup files there.

**Other users' homes** are no longer listed. No location Kubetail finds reaches one at its
resolved path, Linuxbrew's prefix excepted, and no grant holds the homes' folder.

## What holds it

- `loginshell.Confined` and `Snapshot` build every login shell's reads; a failed read of the
  grants, a home that does not resolve or a denied-always list not built in time starts no shell.
- A startup path is `NoWrite`, so no read-write grant reaches what the launch runs. A startup
  file that links elsewhere opens its target alone; a target under the denied-always list or
  Kubetail's directories opens nothing.
- `ZDOTDIR` and `XDG_CONFIG_HOME` move the startup files only when absolute and inside the home.
- `reachesOtherHomes` filters `System` and `Startup`; `CheckFolder` and `CheckStoredFolder`
  refuse a grant holding the homes' folder, so a stored one drops out of every run.

## Acceptance

Run on Linux with bubblewrap, by tests that start the real sandbox: a profile linked into a
folder of the home loads, and what it sources beside its target loads only once that folder is
granted; a link into `~/.ssh` loads nothing; a login bash reads the first of its three login
files and falls back as each is removed; a home with no startup file still resolves its `PATH`;
a run starts with a homes' folder it can pass through but not list, and reads none of a
sibling's world-readable files. CI runs the login shell's tests under Seatbelt on macOS, where
`TestTheDataVolumeSpellingReadsNothingThePolicyHides` showed `/System/Volumes/Data` opens nothing
the policy hides.

## Residuals

- A profile line that reads a folder outside its startup files, with no link to show it, loses
  that line until the user grants the folder; Settings says so, and suggests only link targets.
- A folder grant that holds another user's home without holding the homes' folder reads what the
  system lets the user read there.
- A run that held write access to a folder before it became a startup grant may already have
  changed what the next launch loads; making a folder read-only does not undo earlier edits.
