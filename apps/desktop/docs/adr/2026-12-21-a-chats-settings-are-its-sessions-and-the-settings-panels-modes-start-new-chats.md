---
title: A chat's settings are its session's, and the Settings panel's modes start new chats
date: 2026-12-21
scope: cross-cutting
status: Accepted
amended_by:
  - [A chat's sandbox is one live record, and its options sleep outside it](2026-12-22-a-chats-sandbox-is-one-live-record-and-its-options-sleep-outside-it.md)
  - [A run holds the settings it started with](2026-12-22-a-run-holds-the-settings-it-started-with.md)
---

# A chat's settings are its session's, and the Settings panel's modes start new chats

## Context

A chat has four settings in its composer: the sandbox, network, a permission mode and a model.
[Permissions are access levels, a boundary, modes and rules](2026-11-25-permissions-are-access-levels-a-boundary-modes-and-rules-over-one-action.md)
made an account's mode the default for each access level, and a chat's own mode, added later,
could only tighten it: each action was decided under the stricter of the two, and a set looser
than the cluster's mode was refused. So the composer drew the stricter of the two, and a chat at
Manual on a cluster at Read-only read and ran as Read-only.

A chat had no model of its own. Each send named one, and a notice turn, the turn a background
task's end starts, ran on the model of the chat's last answer. Picking another model in the
picker did nothing until the next send, so a background task could report to a provider the user
had just moved away from.

A send also named the mode and network its sender saw, and Local-Server refused one that differed
(`KUBETAIL_CHAT_PERMISSION_MODE_CHANGED`, `KUBETAIL_CHAT_NETWORK_CHANGED`). Both are read at each
decision and each command, so a change made in another window reached the chat anyway.

Claude Code works the other way: Shift+Tab and `/model` change the running session, and
`defaultMode` in `settings.json` only starts new ones. Issue
[#2723](https://github.com/kubetail-org/kubetail/issues/2723) asked for the same.

## Decision

**A chat's settings are its session's, read live.** The mode is read at each action of the
running turn, its subagents and its background work; network as each command starts; the sandbox
from the chat's next turn; the model as each turn starts. `readPolicy`
(`local-server/internal/agent/chat/grants.go`) decides an action on the chat's cluster under the
chat's mode and the current rules alone. An action on a cloud account still takes the stricter of
the chat's mode and that account's.

**The Settings panel's cluster modes are defaults for new chats.** "Every cluster" and each
cluster's mode decide what a new chat's composer starts with, and the creating send names it,
which `chats.permission_mode NOT NULL` stores. They never reach an existing chat. There is no
ceiling: `chatPermissionModeSet` refuses no mode for being looser than the cluster's. No write
takes Auto yet, here or in Settings; an Auto already stored is still decided as auto.

**A chat has a model, and only a selection in the picker sets it.** `chats` holds `provider`,
`model` and `effort`, written by the create and by `chatModelSet`. A notice turn
(`startNoticeTurn`) runs on that model, read when it starts; one that cannot resolve starts no
turn, and the notices ride the next user message. A send runs on the model its composer shows;
Edit, Reload and Ask again on the original answer's; Retry on the original request's. None of
them changes the chat's model. In the webview a pick is a chat switch (`useChatModelSwitch`):
Send waits until the list watch shows the committed revision, and `useChatSwitch` sends the next
set of a switch only after the one out answers, the newest pending value alone.

**A send proves only the sandbox it saw.** The two stale-setting refusals go; a sandbox that
differs is still refused with `KUBETAIL_CHAT_SANDBOX_CHANGED`, since a turn's tools and context
are built for one side of it. A create starts with the network it names.

This replaces, in the permissions ADR, the account mode's role as a ceiling on a chat's actions
on its cluster. The rest of it stands.

## Alternatives considered

- **Keep the cluster's mode as a ceiling.** The composer would have to draw two modes, or draw
  the stricter and run it while the chat stores another, and a user who wants one chat looser than
  the cluster's default has to change the default for every chat. No user has asked for a
  ceiling; it can come back as its own setting.
- **Have a chat follow its cluster's mode until the user picks one.** A change in Settings would
  then reach a running turn silently, from a panel that does not show the chat. Storing the mode
  at creation keeps every change to a chat's work in that chat's composer.
- **Keep the notice turn on the last answer's model.** The picker would show one model while a
  background task reports to another, perhaps another provider. Making the pick the chat's model
  matches what the picker shows.
- **Keep the stale mode and network refusals.** They refused a send for a change that reaches the
  chat at its next action whatever the send names, and the user had to send again to get the same
  result.

## Consequences

Picking a model authorizes sending the chat's history to its provider, as a send does: the next
notice turn goes there with no send. Browsing the picker's Provider submenu or opening the picker
changes nothing. A send from a window that has not seen another window's pick runs on the model
it shows, and a notice turn after it on the chat's model; the send names its model and the notice
turn has no sender, so this is the rule, not a race.

A script in the webview can set a chat on a read-only cluster to Manual, as it can already set
any account's mode through Settings' mutation. Neither takes Auto, which the composer and
Settings offer as *Coming soon*.

## Revisit when

Users ask for a mode a chat cannot loosen past, or a team shares one machine's settings.
