---
title: Draw each scope's rule in the scope menu
date: 2026-12-28
scope: frontend
status: Accepted
---

# Draw each scope's rule in the scope menu

## Context

[Dock the approval request above the composer](2026-12-28-dock-the-approval-request-above-the-composer.md)
drew the rule the picked scope writes under the decision row. A rule names its cluster and
namespace, so it can be long: *Allow writes in calm-montreal.us-east-1.aws.logmonster.dev /
kstack-cloud*. In the dashboard's narrow sidebar it wrapped over two or three lines, and the pinned
footer grew taller than the body above it. While text was folded, the row also held the hint *Show
all of the request to approve it*.

## Decision

The decision row holds controls alone: the scope menu, Approve and Deny, with a failed decision's
error above them. The open menu draws under each scope's label the rule that scope writes, in
Local-Server's words, through `VisibleText` (`ScopePicker` in
`src/components/chat/chat-transcript/transcript.tsx`). *Once* writes no rule, so it draws none. The
menu is wider than its trigger, and a rule wraps inside it.

The hint *Show all of the request to approve it* ends the body, next to the folds it is about.

This replaces the dock ADR's sentence on the rule under the row. The rest of that ADR holds.

## Alternatives considered

- **Keep the rule under the row.** The footer is pinned, so each line it gains is a line the body
  loses, and the narrow sidebar has the fewest to spare.
- **Draw the picked scope's rule at the top of the body.** What is approved leads the body. A rule
  above it would push the action down.
- **Drop the rule.** A scope's label alone does not say how far its grant reaches.

## Consequences

- The footer is one row high however long a rule is.
- A rule is read only by opening the menu. A user who approves without opening it has not read the
  rule of the scope the menu shows. So the menu starts on *Once*, which writes none: [start the
  scope menu on Once and keep a chat's last pick](2026-12-28-start-the-scope-menu-on-once-and-keep-a-chats-last-pick.md).
- The open menu shows the rules together, so the user can compare the scopes before picking one.

## Revisit when

A rule reaches further than its scope's label suggests, such as a chat rule wider than one
namespace.
