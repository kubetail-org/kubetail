---
title: Dock the approval request above the composer
date: 2026-12-28
scope: frontend
status: Accepted
amended_by:
  - [Draw each scope's rule in the scope menu](2026-12-28-draw-each-scopes-rule-in-the-scope-menu.md)
  - [Start the scope menu on Once and keep a chat's last pick](2026-12-28-start-the-scope-menu-on-once-and-keep-a-chats-last-pick.md)
---

# Dock the approval request above the composer

## Context

Requests sat inline in the transcript, after their answer's text. One could wait out of view, an
answer streaming above could slide Approve along, and a long request put its buttons a scroll away.
Approve armed only once its place on screen had held for 500ms (`useHeldStill`), a check that grew
with each thing that could move it.

## Decision

`RequestDock` (`src/components/chat/chat-transcript/transcript.tsx`) draws the chat's first waiting
request in the transcript's sticky footer, above the composer, and counts the rest.

**The title and the decision are pinned; only the body between them scrolls.** Approve does not wait
for the body to be scrolled through. What is approved leads the body: the command, the path, the URL
or the action's summary. Text cut by `cutText` still folds behind a button Approve waits on.

**The decision is one row**: a scope menu of *Once*, *This command*, *This chat* and *Always*, then
Approve and Deny. The menu starts on *This chat*. The rule the picked scope writes is drawn under the
row, in Local-Server's words.

**Approve arms `APPROVE_ARM_MS` (500ms) after its request appears, and again after the window takes
focus** (`useArmedAfter`, `src/lib/armed-after.ts`). The dock keys a request on its approval, so the
next request, which takes the last one's place, waits its own 500ms. Nothing else disarms it. This
amends [an agent runs in the background](2026-09-25-an-agent-runs-in-the-background.md), whose
Approve armed once its place on screen had held.

## Alternatives considered

- **Approve waits until the body has been scrolled to its end.** It makes the user scroll every long
  request, and a forced scroll is skimmed, not read.
- **Keep arming on the place on screen.** It guards a move the dock all but removes, and disarms
  Approve on the user's own scroll.
- **No delay.** A second click on the last request's Approve would approve the next one unread.
- **Start the menu on *Once*.** A chat that changes a namespace would ask on every change.

## Consequences

- A part of a long request below the visible body, such as the end of a diff, can be approved
  unseen: CMD-94.
- One click on Approve, with the menu untouched, writes a chat rule: CMD-95.
- The dock still moves when the composer grows or the window resizes, and a click aimed elsewhere
  just then can land on an armed Approve: CMD-96.
- A request drawn outside the dock, or kept mounted while another takes its place, starts no wait of
  its own: the delay counts from the mount.
- A change that moves what is approved down the body breaks the premise of the pinned decision.

## Revisit when

A request kind's deciding detail cannot lead its body, the dock moves on its own while a request
waits, or requests are drawn anywhere but the dock.
