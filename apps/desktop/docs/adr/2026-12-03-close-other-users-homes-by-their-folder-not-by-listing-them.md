---
title: Close other users' homes by their folder, not by listing them
date: 2026-12-03
scope: sidecar
status: Accepted
---

# Close other users' homes by their folder, not by listing them

## Context

The denied-always list named every entry of the homes' folder (`/home`, `/Users`) but the user's
own, read at each run. A home made after a run started was not on it; a folder the user cannot
list (`/home` at `0711`) listed none; a home nested below an entry (`/home/company/alice`) took
its entry for another user's. Each run listed the folder, which can stall on a network mount.

## Decision

**No location Kubetail finds reads another user's home, and no grant holds the homes' folder.**
`sandbox.reachesOtherHomes` drops a toolchain, shell, system or startup location whose resolved
path holds the homes' folder, or lies under it outside the user's home and the named tool
prefixes (`homesTools`: Linuxbrew's `/home/linuxbrew/.linuxbrew`; none on macOS). A home that is
the homes' folder reads only its own entries, reached through no link. A shell `PATH` folder is
searched only where every run reads already, so the same rule holds it. `settings.CheckFolder`
and `CheckStoredFolder` refuse (`homes`) the homes' folder, a folder above it and one between it
and the user's home, for a new grant and a stored one alike. `Never` lists no home.

## Alternatives considered

- **Keep listing the homes.** It cannot see a home made later or a folder it cannot list, and it
  misreads a nested home.
- **Refuse every grant inside another user's home.** Without listing accounts Kubetail cannot
  tell a shared folder from a home; the system checks every read, and the user chose the folder.

## Consequences

A grant of a folder that holds another user's home without holding the homes' folder reads what
the system lets the user read there. `/Users/Shared` has no read of its own; it needs a grant.
A new tool prefix inside the homes' folder is a `homesTools` entry, a security change.

## Revisit when

Kubetail supports a platform whose homes do not share one folder.
