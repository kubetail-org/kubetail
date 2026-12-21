# Security record — a send names the mode in effect, 21 December 2026

**Subject:** every way to start a turn names the permission mode the composer's button shows,
and Local-Server refuses a turn whose mode it works out differently. The decision is
[ADR: a send names the mode in effect on its button](../adr/2026-12-21-a-send-names-the-mode-in-effect-on-its-button.md).
It changes what [a chat's permission mode](2026-12-16-a-chats-permission-mode.md) said of a
send and a resend. The living model is [security-model.md](../security-model.md) (KUBE-60).

## What changed

Until now `chatSend` named the chat's own mode, and a send whose own mode differed from the
chat's was refused; a change to the cluster's mode went unseen, and `chatResend` named no mode.

- **A send names the mode in effect.** `chatSend` and `chatResend` carry
  `permissionModeInEffect`, the stricter of the chat's own mode and its cluster's, the
  cluster's alone while the chat follows it. The transaction that reserves the turn works it out
  from the rows and refuses a send that names another with
  `KUBETAIL_CHAT_PERMISSION_MODE_CHANGED`, writing nothing: the cluster's mode changed before a
  send (`TestASendIsRefusedWhenItsClustersModeChanged`), the chat's own before a resend
  (`TestAResendIsRefusedWhenItsChatsModeChanged`, refused before any task stops), and either
  after a resend's admission (`TestAResendIsRefusedWhenTheModeChangesAfterItsAdmission`).
- **A create is checked too**, from the mode it names for the new chat
  (`TestASendThatCreatesAChatIsRefusedWhenItsClustersModeChanged`).
- **The word is compared, not the modes behind it**
  (`TestASendComparesTheModeInEffect`), and Local-Server and the webview work it out alike
  (`TestTheModeInEffectIsTheStricterOfTheChatsAndItsClusters`, `mode-in-effect.test.ts`).
- **A turn in the sandbox that names none is refused** with `KUBETAIL_VALIDATION_ERROR`, and a
  cluster mode that cannot be read refuses the send
  (`TestATurnInTheSandboxNamesItsModeInEffect`, `TestASendWhoseModeCannotBeReadIsRefused`).
- **The composer names what it draws, and waits with nothing drawn.** Send, Ask again, Edit and
  Reload name the word on the button; while the cluster's mode, the chat's or the sandbox's state
  is unknown they wait. A refusal keeps the draft and says the mode changed
  (`composer.test.tsx`, `transcript.test.tsx`, `chat-outbox.test.tsx`).

## The bound

The check runs once, when a turn starts. Each action is still decided under the modes as they are
when it runs (`policyFor`), so a mode changed during a turn applies from its next action, and
nothing runs that the settings refuse, checked or not.

## What is not checked

- **A turn outside the sandbox**, a machine with no sandbox's included. Modes decide only what
  sandboxed commands send; outside, every command asks with its exact text, and the button names
  no mode (`TestATurnInTheSandboxNamesItsModeInEffect`). A send that saw outside while the chat
  went back in is refused by the sandbox switch's own check.
- **Cloud accounts.** A chat acts on each under its own mode, capped by the chat's; the button
  shows the cluster's alone, and that is what is checked.

## Script in the webview

A script in the page can name any mode, as it can set the modes themselves (boundary 1). A mode
it names that differs only refuses its own send; one that matches starts a turn under the mode
the settings already hold.
