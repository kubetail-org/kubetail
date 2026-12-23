---
title: A chat's sandbox is one live record, and its options sleep outside it
date: 2026-12-22
scope: cross-cutting
status: Accepted
amended_by:
  - [A sandbox is one stored record of a switch and its capabilities](2026-12-22-a-sandbox-is-one-stored-record-of-a-switch-and-its-capabilities.md)
  - [A run holds the settings it started with](2026-12-22-a-run-holds-the-settings-it-started-with.md)
---

# A chat's sandbox is one live record, and its options sleep outside it

## Context

A chat had two peer switches, the sandbox and network, and a rule between them: network existed
only in the sandbox. Five places kept that rule: the `UPDATE` that cleared network on leaving, the
network mutation's refusal, the create, the outbox entry and the composer.

[A chat's settings are its session's](2026-12-21-a-chats-settings-are-its-sessions-and-the-settings-panels-modes-start-new-chats.md)
made the mode and network live, and left the sandbox fixed for a turn. So a user who turned the
sandbox on while a turn or a background agent ran outside confined nothing already working, though
that is when they want it. A send also had to prove the side its sender saw, since the turn would
hold it to the end.

## Decision

**Every command runs under the chat's sandbox and network as they are when it is authorized,
whenever its turn or agent started. An authorized command keeps the environment it was authorized
with.** A command is authorized when its gate lets it run unasked, or when the user's approving
answer commits.

**The sandbox is one record.** `Chat.sandbox` holds `enabled` and `network`. `chatSandboxSet` takes
a patch and writes what it names in one statement; a create names the record whole. Local-Server
refuses only what the machine cannot do: outside with no sandbox, and network on where it is
unavailable.

**An option sleeps outside the sandbox.** Leaving keeps `network` as it is, and coming back applies
it again unasked, since back in is narrower than outside. The folder grants and the permission mode
follow the same rule.

**The gate reads the record once per call, and the run takes the approval's side and network.** An
approval that names neither side authorizes nothing, an unread record refuses the command, and a
sandboxed run that cannot be made fails. Nothing falls back to an unconfined run.

**A request is good for one generation.** `chats.sandbox_generation` moves with each change of
`enabled`. The writes that open a request and commit its approving answer compare it with the one
the gate read, and a set withdraws every waiting command of an older one. A withdrawn call ends
`Withdrawn` and never runs.

**The model is told.** The `## Sandbox` section goes again before a run's next model call when it
changed, a result says where its command ran when that differs from what the run was told, and a
withdrawn call's refusal says where commands run now.

**No send proves a setting, and no message overrides one.** `KUBETAIL_CHAT_SANDBOX_CHANGED`,
`networkThisTurn` and `sandboxDisabledThisTurn` are gone. Network keeps two scopes: the chat's
option and one command's own request.

This replaces, in earlier ADRs:

- in *A chat's settings are its session's*, the sandbox read at the next turn and *A send proves
  only the sandbox it saw*;
- in [leaving the sandbox is the user's switch](2026-09-30-leaving-the-sandbox-is-the-users-switch-for-a-chat.md),
  *The turn reads the switch once*;
- in [a new chat starts with its default](2026-11-27-a-new-chat-starts-with-its-default-and-a-message-can-leave-the-sandbox-for-its-turn.md),
  the message's override and network cleared on leaving;
- in [network is the user's switch](2026-10-04-network-is-the-users-switch.md), the toggle for one
  message;
- in [a new chat starts where its switch says](2026-12-19-a-new-chat-starts-where-its-switch-says.md),
  the override kept on the wire.

## Alternatives considered

- **Keep the sandbox fixed for a turn.** Turning it on would then reach no agent already working,
  and the composer would show a side that the running work is not on.
- **Let a waiting request follow the switch.** The user would approve a request drawn for one side
  and have it run on the other. Asking again costs a model round and keeps the request exact.
- **Compare the side instead of a generation.** Outside, in and outside again would bring back a
  request the user had left behind.
- **Clear network on leaving.** The user would set it again after each trip outside. The dialog
  that turns it on says the chat remembers it.

## Consequences

- Turning the sandbox on confines the next command of every agent working on the chat. It stops
  nothing already approved or running.
- A chat that comes back in has the network it left with, with no dialog. The trigger's globe shows
  it.
- Another setting of the sandbox is an option of the record and follows the same rule.
- A mid-turn change adds a section to the run's next model call, so the prompt cache keeps its
  prefix.

## Revisit when

The task UI can stop or move work already running, or an option appears that has a meaning outside
the sandbox.
