---
title: A new chat starts where its switch says
date: 2026-12-19
scope: cross-cutting
status: Accepted
amended_by:
  - 2026-12-22-a-chats-sandbox-is-one-live-record-and-its-options-sleep-outside-it.md
  - 2026-12-22-a-sandboxs-capabilities-start-at-their-scopes-default.md
---

# A new chat starts where its switch says

## Context

[A new chat starts with its default, and a message can leave the sandbox for its turn](2026-11-27-a-new-chat-starts-with-its-default-and-a-message-can-leave-the-sandbox-for-its-turn.md)
gave the composer's sandbox popup two controls. An open chat had its switch. A message had a
toggle that ran its turn alone outside. A new chat had no switch: it started with its cluster's
default, and Local-Server refused a create that named any other value.

So a user who wanted one chat outside had two poor choices. The message's toggle ran only the
first turn outside, and the second fell back into the sandbox without a word. Changing the
cluster's default in Settings moved every chat started after it. The toggle read as the chat's
switch, so its turn's end was a surprise.

This ADR replaces the earlier one's decision *A create names the default it saw*, and the
composer's drawing of the message's toggle. The rest of it holds: the defaults, their confirm,
and the override on the wire.

## Decision

**A new chat starts where its switch says.** The composer's sandbox popup draws one switch, the
chat's, for a new chat as for an open one. A new chat's switch starts at its cluster's default,
and the outbox entry keeps the user's change (`sandboxDisabled` in `src/lib/chat-outbox.tsx`)
until the send that creates the chat. `chatSend`'s `sandboxDisabled` is, for a create, that
switch. The transaction that creates the chat writes it to `chats.is_sandbox_disabled` and reads
no default. A create that names outside on a machine with no sandbox is refused.

**Leaving the sandbox confirms, on a new chat as on an open one.** The switch opens the same
dialog before it moves outside, and only its confirm moves it. Moving back in is immediate.

**The composer draws no toggle for one message.** `chatSend`'s `sandboxDisabledThisTurn` stays
on the wire, refused as before, and nothing in the webview sets it.

## Alternatives considered

**Keep the message's toggle beside the chat's switch.** Two controls that both read "outside"
but last different times is the confusion this replaces.

**Switch the chat right after the create.** The first turn would run outside through the
override, then a second mutation would switch the chat. It takes two writes, and a failed second
write puts the chat back in the sandbox without the user seeing why.

**Keep the default the only way to start a chat outside.** It moves every chat started after it,
which is not what a user deciding about one chat means.

## Consequences

- A create no longer checks a default another window changed meanwhile. It cannot run anywhere
  the user did not see: the switch shows where the chat starts, and the send names that.
- The default is the switch's starting point and nothing more. Nothing in Local-Server reads it.
- `chatSend`'s argument means the same for a create and a send: the chat's switch as its sender
  saw it.
- The per-turn override has no caller in the webview. It can go from the wire if nothing needs it.
