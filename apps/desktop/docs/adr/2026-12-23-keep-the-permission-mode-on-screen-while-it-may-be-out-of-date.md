---
title: Keep the permission mode on screen while it may be out of date
date: 2026-12-23
scope: frontend
status: Accepted
---

# Keep the permission mode on screen while it may be out of date

## Context

The composer's mode button says which permission mode the next message runs under. Another
window can change a mode, or a sandbox default, while this one reconnects, so the last value may
be out of date. [Hold a watch's last result at the fold](2026-12-18-hold-a-watchs-last-result-at-the-fold.md)
had the composer's modes and a new chat's sandbox default opt out of the hold, and an open chat's
mode was dropped until the chat list was live.

So the button vanished on each reconnect, each switch of the sandbox and each new composer, since
every composer opened watches of its own, and the model picker beside it moved.

## Decision

**The last mode stays drawn, disabled, and Send waits.** Nothing is sent, and no mode is picked,
until the mode is known to be current.

**The window holds one watch of each.** `PermissionModesProvider` and
`SandboxDefaultsProvider`, mounted by the `_app` route, hold the last value at the fold and answer
`live` beside it. A move to another cluster holds none of the last one's sandbox default, and a
cluster's mode is looked up by its ID.

**An open chat draws its record's mode as soon as it arrives.** While a press of its sandbox
switch is out, the button keeps the stored side's mode until the watch shows the commit.

Both the provider and Settings read a default through `useSandboxDefaults`. Settings edits the value
it draws, so it draws none that is not `live`.

## Alternatives considered

**Hide the mode while it may be out of date.** It never shows a wrong mode, but the row moves on
every reconnect. A held Send protects the user as well, since nothing runs under the label.

**Hold the last mode in the button.** The hold would outlive the request it belongs to, as the
view holds the fold replaced did, and a new composer would still start with none.

## Consequences

- The label can be out of date while it is disabled. Whatever sends or sets by it must wait for
  `live`: a new way to send that does not would run under a mode the user did not see.
- Each app window keeps both watches open, whether or not a composer is drawn.
- A replay Local-Server refuses holds nothing, so the button then names no mode, in its place.
