# Security record — the request is docked above the composer, 28 December 2026

**Subject:** where the approval request is drawn and how it reads. It updates [background
agents](2026-09-25-background-agents.md), [the command names its
directory](2026-09-23-the-command-names-its-directory.md) and [the user's
variables](2026-11-20-the-users-variables.md). The living model is
[security-model.md](../security-model.md) (CMD-14, CMD-17, CMD-51, CMD-94 to CMD-96, MODEL-51). The
design is in [the ADR](../adr/2026-12-28-dock-the-approval-request-above-the-composer.md).

## What changed

- **Requests leave the answer for a dock above the composer**, always in view. It draws the chat's
  first waiting request, in `approval.id` order across messages, and counts the rest. The composer's
  *Show* is gone.
- **One Approve, with the scope picked beside it.** A grantable action draws a menu of *Once*, *This
  command*, *This chat* and *Always* in place of four allow buttons, and Approve sends the pick. The
  rule the pick writes is drawn under the menu.
- **The directory and the user's variables fold under *Environment*.** Its summary shows a folder
  the call chose, whole and spelled, or *The chat's workspace*, then every variable's name. A value
  with a line break or an invisible character opens the field.
- **Approve arms on a delay**: 500ms after its request appears, and again after the window takes
  focus, in place of arming once its place on screen had held.

## What holds

- Approve is a click on the drawn request, live on a `Pending` approval while its message's
  `awaitingApproval` holds. No shortcut and no default button approves, and nothing moves focus to
  Approve.
- Folded text still holds Approve back.
- A destructive change and an access control change outside a namespace are not grantable, so they
  ask each time.
- The next request waits its own 500ms, so a second click on the last Approve cannot approve it.
- A running card's *Waiting on you* focuses the dock, never a button in it.

## What it costs

- **The end of a long request can be approved unseen.** The decision is pinned and Approve does not
  wait for the body to be scrolled through. What is approved leads the body. CMD-94.
- **One click on Approve writes a chat rule.** The menu starts on *This chat*, and the rule drawn
  under it can allow more than the drawn action, such as every write in its namespace. CMD-95.
- **A click aimed elsewhere can land on an armed Approve** when the composer grows or the window
  resizes: only the request appearing and the window taking focus start the wait. CMD-96.
- **A plain variable's value is one click away**, and Approve does not wait on the field. The values
  are the user's own, written in Settings; no tool and no model output reaches them.
- **A request behind the first is not drawn until the first is decided.** The count says it is
  there.
