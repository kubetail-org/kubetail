---
title: Keep what the user applies in a log window in its URL
date: 2026-12-26
scope: cross-cutting
status: Accepted
amends: [A log window belongs to one app window, and the host keeps the pair](2026-11-04-a-log-window-belongs-to-one-app-window-and-the-host-keeps-the-pair.md)
---

# Keep what the user applies in a log window in its URL

## Context

[A log window belongs to one app window](2026-11-04-a-log-window-belongs-to-one-app-window-and-the-host-keeps-the-pair.md)
put nothing in a log window's URL: the page asks the host what to draw (`log_window_view`). It
rejected encoding the view there, since the view is the model's and the cluster's text, and a
reload would have to trust whatever the URL said.

A grep the user applied from the toolbar still had to survive a reload. It made a round trip
through the host: each viewport push sent the grep in effect beside the viewport, the host bounded
it (4 KiB) and kept it on the window's entry, and `log_window_view` handed it back after a reload.
That cost an IPC argument, host state and Rust tests for a value the host never used. The pushed
viewport already carried the same grep to the app window.

The filters the user applies ([#2853](https://github.com/kubetail-org/kubetail/issues/2853)) need
to survive a reload the same way.

## Decision

**What the user applies in a log window rides in the window's URL as search params; the view still
comes from the host.** The log window's route (`src/routes/logs-window.tsx`) has a `grep` param,
validated as a string. An empty one is kept, since it clears the action's grep. The page writes it
with a `replace` navigate each time the user applies a grep, so Back and Forward don't step through
greps. The grep in effect is the URL's, else the action's. An object's window does the same.

The host keeps no grep. `log_window_viewport` takes `generation` and the opaque `viewport`, and
`log_window_view` answers the source and `generation`. The app window reads the grep in effect from
the viewport, as before.

A grep narrows the view the host paired the window with and nothing more. Only the app's own code
writes the URL: navigation stays on the app origin, and a chat answer's links draw without an
`href`. Local-Server compiles and bounds every grep before it reads (`logline.CompileGrep`), and
before it puts a snapshot's grep in front of the model.

## Alternatives considered

- **Keep the grep on the host's entry.** It works, but it is state, an argument and tests for a
  value only the page reads, and each new user choice would add a field.
- **Keep it in `sessionStorage`.** It survives a reload too, but it is a second store per window
  for what the router already keeps, with keys to name and clear.
- **Encode the view in the URL.** Rejected as before: the view is the model's and the cluster's
  text, and stays with the host.

## Consequences

- A reload keeps the grep with no host state. A log window's URL changes as the user applies one.
- The grep is no longer bounded at the host; Local-Server's bound (`MaxGrep`) applies when it is
  read, and the push's 256 KiB bound still covers the viewport that carries it.
- A grep in the URL skips the toolbar's check read. One Local-Server refuses shows as the viewer's
  refusal, and only a bug could write one.
- The filters of #2853 go in the URL the same way, not in a new host field.

## Revisit when

Log windows are restored on relaunch, when what the user applied would need a home outside the
page.
