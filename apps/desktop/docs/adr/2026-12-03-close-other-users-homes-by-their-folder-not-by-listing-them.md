---
title: Close other users' homes by their folder, not by listing them
date: 2026-12-03
scope: sidecar
status: Accepted
---

# Close other users' homes by their folder, not by listing them

## Context

Kubetail closed other users' homes by listing them. At each run it read the homes' folder
(`/home` on Linux, `/Users` on macOS) and put every entry but the user's own on the
denied-always list. The list had three gaps:

- A home made after a run started was not on it.
- A homes' folder the user cannot list (`/home` at mode `0711`) gave an empty list, so no home
  was closed.
- A nested home was misread. For a user at `/home/company/alice`, the entry `/home/company` was
  taken for another user's home.

Listing also cost every run a read of the folder, which can stall on a network mount.

## Decision

**No location Kubetail finds reads another user's home, and no grant holds the homes' folder.**
Neither rule needs to know which accounts exist.

**A location Kubetail finds** is a toolchain, shell, system or startup location.
`sandbox.reachesOtherHomes` judges each at its resolved path, so a link counts as the folder it
leads to. It drops a location that holds the homes' folder. It also drops one under the homes'
folder that is outside both the user's home and the named tool prefixes (`homesTools`:
Linuxbrew's `/home/linuxbrew/.linuxbrew` on Linux, none on macOS). For Alice, whose home is
`/home/company/alice`:

| Location found | Result |
| --- | --- |
| A tool folder inside `/home/company/alice` | Read |
| `/home/linuxbrew/.linuxbrew` | Read: a named tool prefix |
| A tool folder that links into `/home/company/bo` | Dropped: the target is judged, not the link |
| `/home/company` | Dropped: under the homes' folder, outside her home |
| `/home` | Dropped: the homes' folder |

When the user's home is the homes' folder itself, a location there is read only if no link on
its path leads elsewhere, so sharing that folder with other homes opens none of them. A folder
on the shell's `PATH` opens nothing by itself: a command finds a tool there only where a run
already reads, so the same rule covers it.

**A folder the user grants** is refused by `foldercheck.Check` and `CheckStored`, with the rule
`homes`, when it is the homes' folder, a folder above it, or a folder between it and the user's
home. Alice cannot grant `/home` or `/home/company`; she can grant `/home/company/bo/specs`. A
stored grant is refused as a new one is, so a saved grant of `/Users` drops out of every run.

The denied-always list (`Never`) names no home.

## Alternatives considered

- **Keep listing the homes.** It cannot see a home made later or a folder it cannot list, and it
  misreads a nested home.
- **Refuse every grant inside another user's home.** Without listing accounts Kubetail cannot
  tell a shared folder such as `/home/company/specs` from a home. The system still checks every
  read, and the user chose the folder.

## Consequences

- A grant can hold another user's home when it does not hold the homes' folder: `/home/company`
  for a user whose home is `/home/ana`. It reads what the system lets the user read there.
- `/Users/Shared` has no read of its own; it needs a grant.
- A new tool prefix inside the homes' folder is a `homesTools` entry, a security change.

## Revisit when

Kubetail supports a platform whose homes do not share one folder.
