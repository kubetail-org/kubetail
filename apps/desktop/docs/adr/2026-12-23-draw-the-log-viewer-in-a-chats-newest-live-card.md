---
title: Draw the log viewer in a chat's newest live card
date: 2026-12-23
scope: frontend
status: Accepted
---

# Draw the log viewer in a chat's newest live card

## Context

[A chat's log views open only in log windows](2026-12-21-open-a-chats-log-views-only-in-log-windows.md),
and a card drew eight lines with no controls. To scroll back, grep, pause or select a line in the
view the chat had just opened, the user had to press *Expand* and work in a second window.

`LogViewer` does not depend on the log window. Moving a view's choices between two places is what
that decision removed, since each choice needed a race of its own fixed.

## Decision

**In chat mode the chat's newest live view draws `LogViewer` on its card** (`LogsViewLive`,
`log-cards/live.tsx`). Every other card, and every card in the dashboard's chat, keeps the
eight-line preview. So a transcript mounts at most one viewer. The viewer is the whole card: *Expand* is
an icon at the end of its toolbar, and one line under it names what it reads. The model's description
and the receipt come back with the preview.

**The viewer sits in a box of one height**, 360px, reserved before the chat's cluster is known.
Nothing the viewer draws moves the transcript, and its notices scroll in a capped area of their own, so
the lines keep their room. When a card changes what it draws, it says how much it
grew and the transcript holds the reader's place (`src/lib/transcript-scroll.ts`).

**The wheel scrolls the chat until the user enters the viewer**, with a press or keyboard focus. Until
then a cover beside the scroller keeps the wheel from the lines, so the viewer's core is unchanged. A
press on a button under the cover is handed to it on release.

**Nothing moves on Expand, still.** The log window starts from the call's action, and while it is open
the card is one row that names the view. *Move back to chat* on it closes the window
(`log_window_close`), and a fresh viewer mounts. The same button in the log window's bar shows the chat
first (`log_window_show_chat`), then closes its own window; a refusal, or an app window that could not
be asked, keeps the window. A newer view drops the older card's grep, selection and pause.

**The composer's snapshot has two sources**: the live card and the chat's log windows, whichever the
user was in last (`shownViewOf`). A card counts only once entered, and until its viewer unmounts. An
entry records the highest `focusSeq` among the chat's windows, and the card holds until one passes it.

This replaces two parts of
[the earlier decision](2026-12-21-open-a-chats-log-views-only-in-log-windows.md): a log window is no
longer the only place that reads a view in full, and no longer the snapshot's one source. The rest
stands.

## Alternatives considered

- **The viewer on every card.** Each holds up to 5000 lines and a follow, and a frozen tail would need
  an upper bound in the viewer's core.
- **Let the lines take the wheel at once.** A reader scrolling the chat would stop at each card, and a
  wheel up over it would stop the tail.
- **Count the card in a send as soon as it is drawn.** Every send would carry a view the user may
  never have looked at.
- **Carry the card's grep and selection into the log window.** It brings back the races the earlier
  decision removed.
- **Turn off the engine's scroll anchoring in the transcript.** Chromium's holds the reader's place
  through changes the transcript does not correct itself. Setting a whole `scrollTop` from the place
  before the commit counts once whether or not the engine corrected it first.

## Consequences

- The view a chat has just opened can be read without a second window.
- `useCardResize` reports a card's growth only when the kind of card changes. A change of height that
  is not one moves the transcript.
- The window gives focus back to what had it as the user returns. The card tells that from the user
  entering it, or it would take a send from the log window they had just left.
- Entering the card adds the composer's chip, so the transcript follows its end when the composer changes
  height too. While a control in it is pressed it keeps that control still instead, and follows on
  release: a button that moved from under the pointer would lose its click. A wheel or a scrolling key
  mid-press leaves the scroll to the reader until the release.
- Columns and wrap are saved settings, so a change in the card is the log windows' default too.

## Revisit when

Users ask for the viewer on frozen, `Head` or `At` cards.
