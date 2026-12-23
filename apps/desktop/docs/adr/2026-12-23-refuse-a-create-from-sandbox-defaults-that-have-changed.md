---
title: Refuse a create from sandbox defaults that have changed
date: 2026-12-23
scope: cross-cutting
status: Accepted
---

# Refuse a create from sandbox defaults that have changed

## Context

A new chat's sandbox starts at its scope's defaults
([ADR](2026-12-22-a-sandboxs-capabilities-start-at-their-scopes-default.md)). The composer reads them
from `sandboxDefaultsStateWatch`, and the create names the sandbox it shows, which Local-Server
stores whole. The watch is a stream of its own, so it can still show the old defaults for a moment
after a write commits. Send waited only until the write's mutation answered. A chat created in that
moment, from this window or another, started with a default the user had just changed: full
network access they had turned off, or a cloud platform they had taken away.

## Decision

The defaults carry one revision, the `sandbox.defaults.revision` setting for every scope, which each
set and clear raises in its transaction. `SandboxDefaults.revision` carries it on the mutations' answers
and on the watch, which sends a frame on every write.

`chatSend` names the revision a create's sandbox started from (`sandboxDefaultsRevision`).
`agent/chat` reads the stored one in the create's transaction (`checkSandboxDefaultsRevision`) and
refuses an older one with `ErrSandboxDefaultsChanged`, `KUBETAIL_CHAT_SANDBOX_DEFAULTS_CHANGED` on
the wire, writing nothing. The composer keeps the draft and says the defaults changed; it already
shows the new ones.

In the window that made the change, Send also waits from the press until the composer's watch shows
the revision the write committed (`useWatchedSwitch`, `useSwitchingUntilWatched`), whichever
scope it wrote, so that window is never refused. After the refusal, Send waits until the watch
shows a revision past the one the refused create named, so the user is not refused twice for one
change.

## Alternatives considered

- **Wait for the mutation's answer alone.** The gap this closes.
- **Tell other windows that a change is out**, by an event or `localStorage`. The message is as
  late as the watch, so a window can still send between the commit and its arrival. Only the store
  that orders both writes can order them.
- **Compare the values a create names with the defaults now.** The user can move a setting in the
  composer before the first send, so a create's sandbox may differ from the defaults by choice.
- **A revision per scope.** A cluster's defaults move when every cluster's do, so its read would
  have to name two revisions. One revision for every scope is simpler, at the cost below.

## Consequences

- A write of any scope's defaults refuses a create on every cluster, one whose defaults it left
  alone included, and the user sends again. Defaults change only by hand, so this is rare.
- Every caller that creates a chat names the revision; one that names none is refused.
- A write that leaves the values as they were still raises the revision, so the watch sends a
  frame for it.

## Revisit when

Defaults change often enough, or on more scopes, that refusing a create on another cluster's change
costs the user.
