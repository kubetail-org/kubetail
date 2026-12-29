# Security record — the scope menu draws each rule and starts on Once, 28 December 2026

**Subject:** where a grantable approval request draws the rule a scope writes, and which scope its
menu starts on. It updates [the request is docked above the
composer](2026-12-28-the-request-is-docked-above-the-composer.md). The living model is
[security-model.md](../security-model.md) (CMD-95). The design is in two ADRs: [draw each scope's
rule in the scope menu](../adr/2026-12-28-draw-each-scopes-rule-in-the-scope-menu.md) and [start the
scope menu on Once and keep a chat's last
pick](../adr/2026-12-28-start-the-scope-menu-on-once-and-keep-a-chats-last-pick.md).

## What changed

- **The rule moves from under the decision row into the scope menu.** The open menu draws under each
  scope's label the rule that scope writes. *Once* writes none. The decision row holds controls
  alone, and *Show all of the request to approve it* ends the body.
- **The menu starts on *Once*,** not *This chat*. One click on Approve, with the menu untouched,
  writes no rule.
- **A chat keeps the scope last approved in it**: *Once*, *This command* or *This chat*, never
  *Always*. Its next grantable request starts on that scope. It is kept in the window's
  `sessionStorage`, keyed by chat (`src/lib/approval-scope.ts`).
- **A scope is kept only once Local-Server accepts the approval**, and one wider than *Once* only if
  the menu was opened on that request. A Deny keeps nothing. A write the store refuses forgets the
  chat's scope.

## What holds

- Each rule is in Local-Server's words, drawn through `VisibleText`.
- Approve sends the scope the menu shows. It arms on its delay, and folded text holds it back.
- A kept scope reaches no other chat and no other window. A stored value that is not a kept scope
  reads as *Once*.
- A destructive change and an access control change outside a namespace are not grantable, so they
  ask each time.

## What it costs

- **A rule is read only by opening the menu.** The closed menu shows the scope's label, not its
  rule.
- **A kept scope's rule is one click away.** Once the user approves with *This chat* or *This
  command*, the chat's later requests start on it. Each writes its own rule, which the user reads
  only by opening the menu again. The first such approval comes after the menu drew its rule.
  CMD-95.
