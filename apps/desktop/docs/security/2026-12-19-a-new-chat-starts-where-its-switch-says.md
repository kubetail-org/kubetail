# Security record — a new chat starts where its switch says, 19 December 2026

**Subject:** the composer's sandbox popup draws one switch, the chat's, for a new chat as for an
open one, and no toggle for one message. A new chat starts where its switch says. The decision is
[ADR: a new chat starts where its switch says](../adr/2026-12-19-a-new-chat-starts-where-its-switch-says.md),
which amends [a new chat starts with its default, and a message can leave the sandbox for its turn](../adr/2026-11-27-a-new-chat-starts-with-its-default-and-a-message-can-leave-the-sandbox-for-its-turn.md).
The living model is [security-model.md](../security-model.md).

## What changed

Until now a new chat started with its cluster's default, and a create naming another value was
refused ([new-chat defaults and a message's override](2026-11-27-new-chat-defaults-and-a-messages-override.md)).

- **A create starts where its sender chose.** The transaction writes the send's `sandboxDisabled`
  and reads no default (`TestANewChatStartsWhereItsSenderChose`). With no sandbox, a create that
  names outside is refused and writes nothing (`TestACreateOutsideIsRefusedWithoutASandbox`).
  *Since 21 December 2026* a create also starts with the network it names, refused where network
  is unavailable or outside the sandbox → [a chat's settings are its
  session's](2026-12-21-a-chats-settings-are-its-sessions.md).
- **A new chat's switch confirms as an open chat's does.** Turning it off opens the switch's
  dialog, and only the confirm moves it; turning it on is immediate. The switch rides the outbox
  entry and goes with the send that creates the chat, and a held create draws it as it left, fixed
  until Retry or Discard (`composer.test.tsx`, `sandbox-popover/popover.test.tsx`,
  `sandbox-switch.test.tsx`).
- **No toggle for one message is drawn.** The override stays on the wire, refused as before
  (`TestAnOverrideIsRefusedWithoutASandboxOrWithNetwork`), and nothing in the webview sets it.

## The bound

The model still has no flag. Only the user's click and the dialog's confirm move a chat, new or
open, outside the sandbox. Every command outside still asks with its exact text.

## What a create no longer checks

A create no longer refuses a default another window changed after the composer drew it. The
check guarded a chat starting somewhere its sender did not see. The switch now shows where the
chat starts and the send names that, so the chat runs where its sender saw it would, whatever
the default says by then.

## Prompt injection

An instruction in cluster text can make the model ask the user to start a chat outside. It cannot
move the switch.

## Residuals

- **A chat started outside stays outside.** Every later turn runs unconfined until the user
  switches it back. This is [the bash tool](2026-09-18-bash-tool.md)'s residual, as for an open
  chat switched outside.
