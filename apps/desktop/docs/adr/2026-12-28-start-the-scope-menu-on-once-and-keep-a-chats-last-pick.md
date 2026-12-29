---
title: Start the scope menu on Once and keep a chat's last pick
date: 2026-12-28
scope: frontend
status: Accepted
---

# Start the scope menu on Once and keep a chat's last pick

## Context

[Dock the approval request above the composer](2026-12-28-dock-the-approval-request-above-the-composer.md)
started a grantable request's scope menu on *This chat*, so that a chat changing one namespace asks
once. One click on Approve then wrote a chat rule, which can allow more than the drawn action, such
as every write in its namespace. The rule was drawn under the menu, so the user could read it first.

[Draw each scope's rule in the scope menu](2026-12-28-draw-each-scopes-rule-in-the-scope-menu.md)
moves the rule into the menu. Left on *This chat*, the menu would let that one click write a rule the
user never read.

## Decision

**The menu starts on *Once*,** which writes no rule.

**A chat keeps the scope the user last approved with, and its next grantable request starts on
it** (`src/lib/approval-scope.ts`). Four limits apply:

- Only *Once*, *This command* and *This chat* are kept. *Always* writes a rule for every chat on the
  cluster, so the user picks it each time.
- A scope is kept only once Local-Server accepts the approval. A Deny keeps nothing.
- A scope wider than *Once* is kept only if the menu was opened on that request, so its rule was
  drawn. A key on the closed menu can change the pick without drawing anything.
- A scope is kept per chat, in the window's `sessionStorage`. It never reaches another chat or
  another window. If the store refuses a write, the chat forgets its scope and starts on *Once*
  again.

This replaces the dock ADR's sentence that the menu starts on *This chat*. The rest of that ADR
holds.

## Alternatives considered

- **Keep starting on *This chat*.** A chat rule the user never read is one click away, on the first
  request of every chat.
- **Start on *Once* and keep nothing.** A chat that makes many changes makes the user pick a wider
  scope again on every request.
- **Keep the pick across chats.** A wider scope chosen in one chat would start every other chat's
  requests, where the user made no such choice.
- **Keep *Always* too.** One click could then write a rule for every chat on the cluster.

## Consequences

- A chat writes no rule until the user picks a scope wider than *Once* from the open menu, where its
  rule is drawn.
- After that, the chat's requests start on the kept scope. Each writes its own rule, drawn only in
  the menu, so one click on Approve can write a rule the user did not read for that request: CMD-95.
- A reload keeps the window's scopes. A new window starts every chat on *Once*.

## Revisit when

Users approve many requests in a row on a kept scope without opening the menu.
