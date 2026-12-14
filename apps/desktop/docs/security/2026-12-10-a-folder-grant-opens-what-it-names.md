# Security record — A folder grant opens what it names, 10 December 2026

**Subject:** the sandbox stops closing two kinds of folder by name: other users' homes, which
the denied-always list named by listing the homes' folder, and `~/Documents`, `~/Desktop` and
`~/Downloads`, the `Closed` list. Nothing replaces either. The decision is [ADR: let a folder
grant open what it names](../../../../local-server/docs/adr/2026-12-10-let-a-folder-grant-open-what-it-names.md), which
amends [the sandbox's zones are Kubetail's lists](../../../../local-server/docs/adr/2026-10-02-the-sandboxs-zones-are-kubetails-lists.md).
It narrows the denied-always list of [Bash runs in a sandbox](2026-09-28-bash-runs-in-a-sandbox.md)
and widens what a grant of [path grants](2026-10-04-path-grants.md) opens. The living model is
[security-model.md](../security-model.md) (SBX-3, SBX-15, SBX-49, SBX-50).

## What changes

- **`Never` names no other user's home and reads no folder to build its list.** A home made
  after launch, and one under a homes' folder the user cannot list, are treated like any other
  (`TestNeverNamesNoOtherHome`).
- **A grant may hold another user's home**: `/home`, `/Users`, a folder above them but `/`, a
  folder inside another home, `/Users/Shared/specs`. It reads what the system lets the user read
  there (`TestTheHomesFolderCanBeGrantedReadOnly`).
- **The documents folders are ordinary folders of the home.** A grant of the home reads them
  (`TestAGrantOfTheHomeReadsDocumentsButNotItsNeverPaths`), and a read-write grant of one is held
  to the write rules of any folder.

## What holds it

- With no grant, no run reads another home or the documents folders: the sandbox reads the
  system's folders and the toolchain folders Kubetail lists alone. Through the real sandbox a
  sibling's file is unreadable, one made after the sandbox started and one in a homes' folder
  that cannot be listed included (`TestWithNoGrantASiblingHomeIsUnreadable`), and on macOS
  through both `/Users` and `/System/Volumes/Data/Users`
  (`TestASiblingsFileIsUnreadableThroughEitherSpellingOfUsers`).
- A grant opens its own subtree alone: not the rest of the home it sits in, not a link inside it
  that leads out, not the user's home (`TestAGrantInsideAnotherHomeOpensOnlyItsSubtree`).
- Under any grant the user's denied-always paths and Kubetail's directories stay shut
  (`TestAGrantOfTheHomesFolderKeepsTheUsersNeverPathsShut`,
  `TestADeniedAlwaysPathStaysHiddenUnderAGrantedHome`).
- The sandbox runs as the user, so the system's permissions close what the user cannot read.
- A read grant of the home or a folder above it draws the wide warning, which for a folder above
  the home names other users' files (`warns of a wide folder as it is typed`).

## What widens

- **Under a folder the user granted, a sandboxed command reads other users' world-readable
  files.** The denied-always list is relative to the user's own home, so another user's
  credentials kept world-readable are not covered.
- **A grant of the home reads the documents folders**, and any secret the user keeps there.
- **On macOS a read of a documents folder can raise the system's privacy prompt for Kubetail**,
  since a sandboxed command is charged to it. Settings notes this beside a grant inside one of
  those folders, not beside a grant of the home.

Each is accepted: the user chose the grant, after the wide warning where it holds the home, and
their own terminal reads the same files.
