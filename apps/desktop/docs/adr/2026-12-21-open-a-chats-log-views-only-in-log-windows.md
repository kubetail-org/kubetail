---
title: Open a chat's log views only in log windows
date: 2026-12-21
scope: cross-cutting
status: Accepted
amended_by: 2026-12-23-draw-the-log-viewer-in-a-chats-newest-live-card.md
---

# Open a chat's log views only in log windows

## Context

[A log window belongs to one app window](2026-11-04-a-log-window-belongs-to-one-app-window-and-the-host-keeps-the-pair.md)
let a view move: a transcript card's Expand focused it in the right sidebar, and *Open in window*
took it from there into a log window, with the grep and the timestamp settings the user had
chosen.

The move copied those choices when the open was queued, while the sidebar kept the view and its
toolbar until the host answered. An edit in between was lost: a toolbar edit, a grep whose check
landed late, a choice dropped because its saved setting changed. Each needed a fix of its own,
and the host held a second copy of the choices for the window to start from.

## Decision

**A chat's log view opens only in a log window.** A card's one button (*Expand*, *View around
this*) opens the call's window, and *Show window* surfaces the one it has. Chat mode's right
sidebar holds the chat's context alone, and the webview keeps no focused view.

**Nothing moves.** `log_window_open` carries the page and the source. A window starts from its
call's action and holds its own grep and timestamp choices. The host keeps one thing of them, the
grep of the window's last viewport push, so a reload keeps it.

**The composer's snapshot has one source**: the chat's log window focused last
(`shownWindowOf`).

This replaces two parts of earlier decisions. In
[a log window belongs to one app window](2026-11-04-a-log-window-belongs-to-one-app-window-and-the-host-keeps-the-pair.md),
a view no longer moves, and no sidebar view wins over a window's. In
[a rich view is a tool call's action](2026-10-18-a-rich-view-is-a-tool-calls-action.md), the
focused view is no longer window state beside the sidebar's: the snapshot is of a log window. The
rest of both stands.

## Alternatives considered

- **Keep the move and lock the sidebar's toolbar until the open settles.** It closed the races we
  had found, but every new choice the viewer gains would have to be carried, bounded by the host
  and locked too.
- **Keep the sidebar's view and drop the choices on the move.** The user would lose a grep they
  had just typed by asking for a larger window.
- **Draw views only in the sidebar.** It shares its width with the chat, which is why log windows
  exist, and it shows one view at a time.

## Consequences

- A view has one owner of its state, so a new toolbar choice needs no change to the open or the
  host.
- A chat can show several views at once, and none takes width from the transcript.
- Reading a view in full always opens another window. The card's inline lines are what the app
  window itself shows.
- A send carries the window's last push, so a change made just before the press can miss it.

## Revisit when

Users ask to read a view in full beside the chat, in one window.
