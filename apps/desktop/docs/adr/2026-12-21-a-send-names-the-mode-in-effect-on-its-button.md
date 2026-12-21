---
title: A send names the mode in effect on its button
date: 2026-12-21
scope: cross-cutting
status: Accepted
---

# A send names the mode in effect on its button

## Context

The composer's permission-mode button names the mode a chat's actions run under: the stricter of
the chat's own mode and its cluster's. `chatSend` carried the chat's own mode alone, and
Local-Server refused a send whose own mode differed from the chat's. `chatResend` carried none.

So a turn could start under a mode its sender never saw. Another window could change the
cluster's mode, which the send did not name, or the chat's own mode before an Edit or a Reload,
which named nothing. Each action was still decided under the modes as they were when it ran, so
nothing ran that the settings refused; what was missing was the promise the sandbox and network
switches keep, that a turn starts under what its sender saw or does not start.

## Decision

Every way to start a turn names the word on the button: `permissionModeInEffect` on `chatSend`
and `chatResend`, which Send, Retry, Ask again, Edit and Reload all pass through. In the
transaction that reserves the turn, Local-Server works the mode out as the button does
(`modeInEffect` and `checkModeInEffect` in `local-server/internal/agent/chat/grants.go`) and
refuses one that differs with `KUBETAIL_CHAT_PERMISSION_MODE_CHANGED`. A resend checks it in
`checkResend` too, before any task stops; a change after that still refuses it.

- **It compares the word, not the modes behind it.** A chat that takes read-only under a
  read-only cluster still shows read-only, and its send runs.
- **A send that creates a chat names it too**, worked out from the mode it names for the chat.
  `permissionMode` stays the mode a created chat starts with; an open chat ignores it.
- **Only a turn in the sandbox is checked.** Modes decide only what sandboxed commands send, and
  outside the sandbox the button names no mode, so the send names none. A turn in the sandbox
  that names none is refused with `KUBETAIL_VALIDATION_ERROR`.
- **The webview works the mode out once** (`src/lib/mode-in-effect.ts`), for the button and for
  every send. With no word on the button, while the settings watch or the chat list reconnects,
  Send, Ask again, Edit and Reload wait.

## Alternatives considered

- **Name both modes and compare each.** A send would be refused for a change that leaves the
  button's word as it was, which the user never sees.
- **Check in the webview alone, blocking Send while either watch reconnects.** The check would
  hold only for the paths that remember to block, and a send that raced a change in another
  window would still start under the new mode.
- **Leave resends unchecked, since each action reads the mode live.** True of each action, but
  the turn's first action could still run under a mode the user never saw.

## Consequences

The check covers every path that starts a turn, and any added later, because it sits where the
turn is reserved. Local-Server and the webview must work the mode out the same way:
`TestTheModeInEffectIsTheStricterOfTheChatsAndItsClusters` and `mode-in-effect.test.ts` pin the
same rows. A resend refused after its admission has already stopped its tasks. The check runs
once, when a turn starts: a mode changed during a turn applies from its next action. Cloud
accounts are checked by nothing here, since the button shows only the cluster's mode.

## Revisit when

The button names a mode for each account a chat acts on, or a send carries a mode for one
message alone.
