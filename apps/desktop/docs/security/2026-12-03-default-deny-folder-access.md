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

**The launch, Refresh PATH and *Import from shell* shells** read three things: what every
sandboxed run reads, their shell's startup files, and the always, read-only grants no write
grant overlaps. They read no other file of the user's, and none of another user's. Their answer
leaves the sandbox, so a startup file can no longer pass on a file it reads elsewhere. A
`~/.zshrc` line that copies a project's `.env` into an exported variable now finds no file.

**The snapshot's shell** keeps its read of the home, the denied-always list included, since
only commands outside the sandbox use its answer. It no longer reads `/`. A home that is the
homes' folder or holds it (`/home`, `/`) reads only its startup files there.

**Other users' homes** are no longer listed. Kubetail drops any location it finds whose
resolved path lies in the homes' folder outside the user's home, Linuxbrew's prefix excepted.
No grant holds the homes' folder: `/home` and `/Users` are refused.

## What holds it

- `shellexec`'s `confinedStart` and `snapshotStart` build every login shell's reads. No shell starts when
  the grants cannot be read, the home does not resolve or the denied-always list is not built
  in time.
- Each grant passes the stored grant's check (`foldercheck.CheckStored`) as the shell's policy
  is built. One that has moved, become a link or holds the homes' folder is left out.
- A startup path is `NoWrite`, so no read-write grant reaches what the launch runs.
- A startup file that links elsewhere opens its target alone. A target under the denied-always
  list or Kubetail's directories opens nothing.
- `ZDOTDIR` and `XDG_CONFIG_HOME` move the startup files only when absolute and inside the home.
- `reachesOtherHomes` filters `System` and `Startup`. `foldercheck.Check` and `CheckStored`
  refuse a grant holding the homes' folder, so a stored one drops out of every run.

## Acceptance

Tests that start the real sandbox ran these cases on Linux with bubblewrap:

- A profile linked into a folder of the home loads. What it sources beside its target loads
  only once that folder is granted.
- A link into `~/.ssh` loads nothing.
- A login bash reads the first of its three login files, and falls back as each is removed.
- A home with no startup file still resolves its `PATH`.
- A run starts with a homes' folder it can pass through but not list, and reads none of a
  sibling's world-readable files.

CI runs the login shell's tests under Seatbelt on macOS. There
`TestTheDataVolumeSpellingReadsNothingThePolicyHides` showed that the `/System/Volumes/Data`
spelling of a path opens nothing the policy hides.

## Residuals

- A profile line that sources a file outside the startup files, through no link, is skipped
  until the user grants its folder. Settings says so, and suggests only link targets.
- A folder grant that holds another user's home without holding the homes' folder reads what the
  system lets the user read there.
- A run that held write access to a folder before it became a startup grant may already have
  changed what the next launch loads. Making a folder read-only does not undo earlier edits.
- The grants are judged as stored. A command that is still running keeps the write access it
  started with, so after its grant is removed it can still change a folder that Refresh PATH
  or Import from shell then reads. Tracked in
  [#2215](https://github.com/kubetail-org/kubetail/issues/2215).
