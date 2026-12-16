---
title: End a tab's wait when its pane finds the chat deleted
date: 2026-12-17
scope: frontend
status: Accepted
---

# End a tab's wait when its pane finds the chat deleted

## Context

[Keep the dashboard chat's open tabs per window, outside the URL](2026-12-16-keep-the-dashboard-chats-open-tabs-per-window-outside-the-url.md)
has an id the `chat` param moves to wait while the tabs' chat list lacks it, until the list holds it
or its tab is closed. The wait is there because the list is open for the window's life: its
Bookmark can predate a chat just created, in this window or another, whose Added frame lands after
the URL moves.

That list's absence alone cannot tell a chat it has yet to deliver from one deleted. A deleted
chat that Back, a History row or a reload's URL names therefore waits forever: its tab reads
*Loading…* while its pane says the chat was deleted, and its id stays in the set.

The chat's pane can tell them apart. `OpenChat` opens a list of its own when it mounts, after the
param moved, so a chat that list lacks after its Bookmark was deleted.

## Decision

The pane reports what it finds. `ChatPane` takes `onDeleted`, which it calls once its list is
whole, its Bookmark landed with no change dropped, and lacks the chat. `DashboardChat` passes it to
the tabs' `markDeleted`, which ends the chat's wait. An active chat the tabs' list lacks and that
no longer waits reads *Deleted chat*, whether or not that list has answered. Its id leaves the set
as any deleted chat's does: once it is not the active chat and a whole list lacks it.

This replaces the end of the amended record's sentence *An id the param moves to before the list
holds it waits until the list holds it or its tab is closed*: the wait also ends when the chat's
pane finds it deleted. The rest of that record stands.

## Alternatives considered

**Wait only on a chat this window created.** The creating window can say so, but a chat another
window created and History opens is just as new to this window's list: its tab would read *Deleted
chat* and, after a switch away, leave the set before its Added frame lands.

**Trust the tabs' list once it has its Bookmark.** That Bookmark can predate the chat, so a chat
just created would read *Deleted chat* until its Added frame lands.

## Consequences

A waiting tab's label takes the pane's verdict on a deletion. The label still follows the tabs'
own list otherwise, so the two can disagree until that list's replay when it misses a change: a
chat it holds whose Deleted frame it dropped keeps its title, and a chat whose Added frame it
dropped reads *Loading…* while the pane draws the chat.

A deleted chat the user leaves before its pane's list lands still waits, hidden in the set, until
the window reloads, as the amended record allows.
